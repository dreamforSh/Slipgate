import type { Context, Hono } from "hono";
import type { z } from "zod";
import {
  configuredPublicBaseUrl,
  DEFAULT_EMAIL_CONFIG,
  EMAIL_TEMPLATE_SAMPLE_VALUES,
  emailTemplateIssues,
  EmailConfigSchema,
  EmailTemplateEventSchema,
  EmailTemplateLocaleSchema,
  PreviewEmailTemplateRequestSchema,
  renderEmailTemplateText,
  UpdateEmailTemplateRequestSchema,
  type EmailTemplateContent,
  type EmailTemplateEvent,
  type EmailTemplateListResponse,
  type EmailTemplateLocale,
  type PreviewEmailTemplateResponse,
  ForgotPasswordRequestSchema,
  ResetPasswordRequestSchema,
  SendEmailCodeRequestSchema,
  TestEmailRequestSchema,
  UpdateEmailConfigRequestSchema,
  type EmailConfig,
} from "@slipgate/contracts";
import { WindowLimiter } from "../insights.ts";
import { renderEmail } from "../mail/layout.ts";
import { sendMail, type MailMessage, type SmtpConfig } from "../mail/smtp.ts";
import { EmailTemplates } from "../mail/templates.ts";
import type { AuthEnv, SessionManager } from "../middleware/auth.ts";
import { clientIp } from "../security/client_ip.ts";
import { decryptSecret, encryptSecret, hashPassword } from "../security/crypto.ts";
import { StoreError, type ControlStore } from "../store/types.ts";
import { BACKEND_MODE_REFUSAL, refusalResponse, type AuthGuards } from "../auth_guards.ts";

export interface MailRouteContext {
  store: ControlStore;
  vaultSecret: string;
  /** Ends the sessions a password reset invalidates (and clears the account's sign-in lockout). */
  sessions: SessionManager;
  /** Test hook: replaces SMTP delivery. */
  deliver?: (cfg: SmtpConfig, msg: MailMessage) => Promise<unknown>;
  /** Captcha, sign-up email policy and backend mode (auth_guards.ts). */
  guards?: AuthGuards;
}

const BLOB_KEY = "email_config";
const CODE_TTL_MS = 10 * 60_000;
const RESET_TTL_MS = 30 * 60_000;
const RESEND_COOLDOWN_MS = 60_000;
/** Reset mails per address per window, whoever asks (keeps a victim's inbox from being flooded). */
const RESET_MAILS_PER_ADDRESS = 3;
const RESET_ADDRESS_WINDOW_MS = 30 * 60_000;

const toHex = (b: Uint8Array) => Array.from(b, (x) => x.toString(16).padStart(2, "0")).join("");
const fromHex = (h: string) => new Uint8Array((h.match(/../g) ?? []).map((x) => Number.parseInt(x, 16)));

async function sha256Hex(text: string): Promise<string> {
  return toHex(new Uint8Array(await crypto.subtle.digest("SHA-256", new TextEncoder().encode(text))));
}

/** Codes and reset tokens are stored only as salted digests. */
export async function digestEmailCode(email: string, code: string): Promise<string> {
  return sha256Hex(`slipgate-email-code:${email.toLowerCase()}:${code}`);
}

function bad(issues: z.ZodIssue[]): never {
  throw new StoreError("bad_request", issues.slice(0, 3).map((i) => (i.path.length ? `${i.path.join(".")}: ${i.message}` : i.message)).join("; "));
}

async function body<T extends z.ZodTypeAny>(c: Context, schema: T): Promise<z.infer<T>> {
  let raw: unknown;
  try {
    raw = await c.req.json();
  } catch {
    throw new StoreError("bad_request", "Malformed JSON request body");
  }
  const parsed = schema.safeParse(raw);
  if (!parsed.success) bad(parsed.error.issues);
  return parsed.data;
}

function isZh(c: Context): boolean {
  return (c.req.header("accept-language") ?? "").toLowerCase().startsWith("zh");
}

/** Mail language of a request (Accept-Language). */
export function mailLocale(c: Context): EmailTemplateLocale {
  return isZh(c) ? "zh" : "en";
}

export { renderEmail };

function templateParams(c: Context): { event: EmailTemplateEvent; locale: EmailTemplateLocale } {
  const event = EmailTemplateEventSchema.safeParse(c.req.param("event"));
  const locale = EmailTemplateLocaleSchema.safeParse(c.req.param("locale"));
  if (!event.success || !locale.success) throw new StoreError("not_found", "No such email template");
  return { event: event.data, locale: locale.data };
}

/** Refusal for a template missing a required variable or using one its event doesn't offer. */
function templateRefusal(c: Context, event: EmailTemplateEvent, subject: string, html: string): Response | null {
  const { missing, unknown } = emailTemplateIssues(event, subject, html);
  if (missing.length > 0) {
    return c.json(
      {
        error: "email_template_missing_placeholder",
        message: `The template must keep ${missing.map((m) => `{{${m}}}`).join(", ")}`,
        missing,
      },
      400,
    );
  }
  if (unknown.length > 0) {
    return c.json(
      {
        error: "email_template_unknown_placeholder",
        message: `This email has no ${unknown.map((m) => `{{${m}}}`).join(", ")}`,
        unknown,
      },
      400,
    );
  }
  return null;
}

export function registerMailRoutes(app: Hono<AuthEnv>, ctx: MailRouteContext): MailService {
  const { store, vaultSecret, sessions } = ctx;
  const ipLimiter = new WindowLimiter(10, 10 * 60_000);
  const resetAddressLimiter = new WindowLimiter(RESET_MAILS_PER_ADDRESS, RESET_ADDRESS_WINDOW_MS);

  async function load(): Promise<{ config: EmailConfig; password: string }> {
    const blob = (await store.ops.getBlob(BLOB_KEY)) ?? {};
    let password = "";
    if (typeof blob.passwordEnc === "string" && blob.passwordEnc) {
      try {
        password = await decryptSecret(fromHex(blob.passwordEnc), vaultSecret);
      } catch {
        password = "";
      }
    }
    const parsed = EmailConfigSchema.safeParse({ ...DEFAULT_EMAIL_CONFIG, ...blob, passwordSet: Boolean(password) });
    return { config: parsed.success ? parsed.data : DEFAULT_EMAIL_CONFIG, password };
  }

  async function ready(): Promise<boolean> {
    const { config } = await load();
    return config.enabled && Boolean(config.host && config.fromAddress);
  }

  async function deliver(msg: MailMessage) {
    const { config, password } = await load();
    if (!config.enabled || !config.host || !config.fromAddress) throw new StoreError("bad_request", "Outgoing mail is not configured");
    const smtp: SmtpConfig = {
      host: config.host,
      port: config.port,
      security: config.security,
      username: config.username,
      password,
      fromAddress: config.fromAddress,
      fromName: config.fromName,
      allowInsecureTls: config.allowInsecureTls,
    };
    return ctx.deliver ? ctx.deliver(smtp, msg) : sendMail(smtp, msg);
  }

  async function siteName() {
    return (await store.ops.getSettings()).siteName || "Slipgate";
  }

  const templates = new EmailTemplates(store);

  /** A portal mail from its (saved or built-in) template; site_name is filled in here. */
  async function renderTemplate(event: EmailTemplateEvent, locale: EmailTemplateLocale, values: Record<string, string>): Promise<EmailTemplateContent> {
    return templates.render(event, locale, { site_name: await siteName(), ...values });
  }

  /** Where reset links point: the configured public URL only, never the request's Host headers. */
  async function publicBaseUrl(): Promise<string | null> {
    return configuredPublicBaseUrl(await store.ops.getSettings());
  }

  /* ---------------- Admin ---------------- */

  app.get("/api/v1/admin/email/config", async (c) => c.json((await load()).config));

  app.patch("/api/v1/admin/email/config", async (c) => {
    const req = await body(c, UpdateEmailConfigRequestSchema);
    const blob = { ...((await store.ops.getBlob(BLOB_KEY)) ?? {}) };
    const { password, ...rest } = req;
    Object.assign(blob, rest);
    if (password !== undefined) blob.passwordEnc = password ? toHex(await encryptSecret(password, vaultSecret)) : "";
    delete blob.passwordSet;
    await store.ops.setBlob(BLOB_KEY, blob);
    return c.json((await load()).config);
  });

  app.post("/api/v1/admin/email/test", async (c) => {
    const { to } = await body(c, TestEmailRequestSchema);
    try {
      await deliver({ to, ...(await renderTemplate("test", mailLocale(c), { email: to })) });
    } catch (err) {
      if (err instanceof StoreError) throw err;
      return c.json({ error: "smtp_failed", message: err instanceof Error ? err.message : String(err) }, 502);
    }
    return c.json({ sent: true });
  });

  /* ---------------- Templates ---------------- */

  app.get("/api/v1/admin/email/templates", async (c) => {
    const res: EmailTemplateListResponse = { items: await templates.list() };
    return c.json(res);
  });

  app.post("/api/v1/admin/email/templates/preview", async (c) => {
    const req = await body(c, PreviewEmailTemplateRequestSchema);
    const values = { ...EMAIL_TEMPLATE_SAMPLE_VALUES, site_name: await siteName() };
    const issues = emailTemplateIssues(req.event, req.subject, req.html);
    const res: PreviewEmailTemplateResponse = {
      subject: renderEmailTemplateText(req.subject, values, false),
      html: renderEmailTemplateText(req.html, values, true),
      ...issues,
    };
    return c.json(res);
  });

  app.get("/api/v1/admin/email/templates/:event/:locale", async (c) => {
    const { event, locale } = templateParams(c);
    return c.json(await templates.get(event, locale));
  });

  app.put("/api/v1/admin/email/templates/:event/:locale", async (c) => {
    const { event, locale } = templateParams(c);
    const req = await body(c, UpdateEmailTemplateRequestSchema);
    const refusal = templateRefusal(c, event, req.subject, req.html);
    if (refusal) return refusal;
    return c.json(await templates.save(event, locale, req));
  });

  app.delete("/api/v1/admin/email/templates/:event/:locale", async (c) => {
    const { event, locale } = templateParams(c);
    return c.json(await templates.restore(event, locale));
  });

  /* ---------------- Public ---------------- */

  app.post("/api/v1/auth/email-code", async (c) => {
    const req = await body(c, SendEmailCodeRequestSchema);
    if (!ipLimiter.allow(`code:${clientIp(c)}`)) throw new StoreError("forbidden", "Too many requests, try again later");
    if (!(await ready())) throw new StoreError("bad_request", "Outgoing mail is not configured");
    // Backend mode, sign-up closed, captcha, then the sign-up email policy: no code for an address that can't register.
    const refused = ctx.guards ? await ctx.guards.emailCodePreflight(c, req) : null;
    if (refused) return refused;
    const last = await store.ops.lastEmailCodeAt(req.email, req.purpose);
    if (last && Date.now() - Date.parse(last) < RESEND_COOLDOWN_MS) {
      throw new StoreError("conflict", "A code was just sent; wait a minute before asking again");
    }
    const code = String(crypto.getRandomValues(new Uint32Array(1))[0]! % 1_000_000).padStart(6, "0");
    await store.ops.saveEmailCode(req.email, req.purpose, await digestEmailCode(req.email, code), new Date(Date.now() + CODE_TTL_MS).toISOString());
    try {
      await deliver({
        to: req.email,
        ...(await renderTemplate("verify_code", mailLocale(c), { email: req.email, code, expires_minutes: String(CODE_TTL_MS / 60_000) })),
      });
    } catch (err) {
      return c.json({ error: "smtp_failed", message: err instanceof Error ? err.message : String(err) }, 502);
    }
    return c.json({ sent: true, cooldownSeconds: RESEND_COOLDOWN_MS / 1000 });
  });

  app.post("/api/v1/auth/forgot-password", async (c) => {
    const { email, captcha } = await body(c, ForgotPasswordRequestSchema);
    if (!ipLimiter.allow(`forgot:${clientIp(c)}`)) throw new StoreError("forbidden", "Too many requests, try again later");
    if (!(await ready())) throw new StoreError("bad_request", "Password reset by email is not available");
    // Links are built from the configured public URL only; without one there is nowhere safe to point.
    const base = await publicBaseUrl();
    if (!base) {
      throw new StoreError("bad_request", "Password reset by email is not available: the site's public URL (API base URL) is not set");
    }
    const gate = ctx.guards ? await ctx.guards.captcha(c, "forgotPassword", captcha) : null;
    if (gate && !gate.ok) return gate.response;
    // Backend mode: only administrators get reset mail (the answer stays the same for everyone).
    const adminOnly = ctx.guards ? await ctx.guards.backendMode() : false;
    const user = await store.findUserByEmail(email);
    // Same answer whether or not the address exists (and when the per-address cap is reached), so
    // the endpoint can't enumerate users and can't be used to flood one inbox from many addresses.
    if (user && user.status === "active" && (!adminOnly || user.role === "admin") && resetAddressLimiter.allow(user.email.toLowerCase())) {
      const token = toHex(crypto.getRandomValues(new Uint8Array(32)));
      await store.ops.savePasswordReset(user.id, await sha256Hex(token), new Date(Date.now() + RESET_TTL_MS).toISOString());
      const link = `${base}/reset-password?token=${token}`;
      try {
        await deliver({
          to: user.email,
          ...(await renderTemplate("reset_password", mailLocale(c), {
            email: user.email,
            link,
            expires_minutes: String(RESET_TTL_MS / 60_000),
          })),
        });
      } catch (err) {
        console.warn(`[slipgate-bff] password reset mail failed: ${err instanceof Error ? err.message : err}`);
      }
    }
    return c.json({ accepted: true });
  });

  app.post("/api/v1/auth/reset-password", async (c) => {
    const req = await body(c, ResetPasswordRequestSchema);
    if (!ipLimiter.allow(`reset:${clientIp(c)}`)) throw new StoreError("forbidden", "Too many requests, try again later");
    const userId = await store.ops.consumePasswordReset(await sha256Hex(req.token));
    if (!userId) throw new StoreError("bad_request", "This reset link is invalid or has expired");
    // Backend mode: a link mailed before the switch only still works for an administrator.
    if (ctx.guards && (await ctx.guards.backendMode()) && (await store.getUserById(userId))?.role !== "admin") {
      return refusalResponse(c, BACKEND_MODE_REFUSAL);
    }
    // Bumps the token version: every session (a stolen one included) ends with the old password.
    await store.ops.setPasswordHash(userId, await hashPassword(req.password));
    sessions.invalidate(userId);
    // The mailbox owner proved control of the account: lift every sign-in limit on it.
    const user = await store.getUserById(userId);
    if (user) sessions.attempts.clearSignIn(user.email);
    return c.json({ reset: true });
  });

  return {
    ready,
    deliver: async (msg: MailMessage): Promise<void> => {
      await deliver(msg);
    },
    siteName,
    renderTemplate,
  };
}

export interface MailService {
  ready(): Promise<boolean>;
  deliver(msg: MailMessage): Promise<void>;
  siteName(): Promise<string>;
  /** Subject and HTML of a portal mail from its saved (else built-in) template; site_name is filled in. */
  renderTemplate(event: EmailTemplateEvent, locale: EmailTemplateLocale, values: Record<string, string>): Promise<EmailTemplateContent>;
}
