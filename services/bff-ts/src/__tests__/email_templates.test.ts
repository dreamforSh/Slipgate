import { describe, expect, it } from "bun:test";
import {
  emailTemplateIssues,
  emailTemplatePlaceholdersIn,
  renderEmailTemplateText,
  type EmailTemplate,
  type EmailTemplateListResponse,
  type PreviewEmailTemplateResponse,
} from "@slipgate/contracts";
import { createBffApp } from "../app.ts";
import type { MailMessage } from "../mail/smtp.ts";
import { officialEmailTemplate } from "../mail/templates.ts";
import { MemoryControlStore } from "../store/memory_store.ts";
import type { ControlStore } from "../store/types.ts";

/**
 * Editable email templates: placeholder rendering and checks, admin list / get / preview / save /
 * restore, and the portal's mails following the saved template in the reader's language. Runs
 * on Postgres too when a preload installs a store factory.
 */

const JSON_HEADERS = { "Content-Type": "application/json" };

type StoreFactory = () => Promise<ControlStore>;

async function bootstrap() {
  const factory = (globalThis as { __slipgateTestStoreFactory?: StoreFactory }).__slipgateTestStoreFactory;
  const store = factory ? await factory() : new MemoryControlStore();
  const mails: MailMessage[] = [];
  const app = createBffApp({
    store,
    jwtSecret: "email-templates-jwt-secret-32-bytes",
    vaultSecret: "email-templates-vault-secret-32-bytes",
    mailDelivery: async (_cfg, msg) => {
      mails.push(msg);
    },
  });
  const call = async <T = Record<string, unknown>>(method: string, path: string, token?: string, body?: unknown, headers: Record<string, string> = {}) => {
    const h: Record<string, string> = { ...JSON_HEADERS, ...headers };
    if (token) h.Authorization = `Bearer ${token}`;
    const res = await app.request(path, { method, headers: h, body: body === undefined ? undefined : JSON.stringify(body) });
    const text = await res.text();
    return { status: res.status, body: (text ? JSON.parse(text) : {}) as T };
  };
  const init = await call<{ accessToken: string }>("POST", "/api/v1/setup/initialize", undefined, {
    siteName: "Tmpl & Co",
    adminEmail: "admin@templates.test",
    adminPassword: "AdminPassword123!",
    allowRegistration: true,
  });
  expect(init.status).toBe(201);
  const admin = init.body.accessToken;
  expect(
    (await call("PATCH", "/api/v1/admin/email/config", admin, { enabled: true, host: "smtp.templates.test", fromAddress: "noreply@templates.test" }))
      .status,
  ).toBe(200);
  return { store, mails, call, admin };
}

describe("email template helpers", () => {
  it("fills placeholders safely and reports missing or unknown ones", () => {
    const values = { site_name: "A&B", email: "x<y>@z.test", code: "123456" };
    expect(renderEmailTemplateText("<b>{{ site_name }}</b> {{code}} {{EMAIL}} {{nope}}", values, true)).toBe(
      "<b>A&amp;B</b> 123456 x&lt;y&gt;@z.test {{nope}}",
    );
    expect(renderEmailTemplateText("{{site_name}}: {{code}}", { site_name: "Multi\nLine", code: "1" }, false)).toBe("Multi Line: 1");
    expect(emailTemplatePlaceholdersIn("{{a}} {{ B }} {{a}}")).toEqual(["a", "b"]);
    expect(emailTemplateIssues("verify_code", "{{code}}", "<p>no code here</p>")).toEqual({ missing: ["code"], unknown: [] });
    expect(emailTemplateIssues("reset_password", "{{site_name}}", "{{link}} {{code}}")).toEqual({ missing: [], unknown: ["code"] });
    // The built-in templates pass their own checks.
    for (const event of ["verify_code", "bind_email", "reset_password", "test"] as const) {
      for (const locale of ["zh", "en"] as const) {
        const t = officialEmailTemplate(event, locale);
        expect(emailTemplateIssues(event, t.subject, t.html)).toEqual({ missing: [], unknown: [] });
      }
    }
  });
});

describe("email template routes", () => {
  it("lets administrators preview, save and restore templates that the portal's mails then follow", async () => {
    const t = await bootstrap();
    try {
      const list = await t.call<EmailTemplateListResponse>("GET", "/api/v1/admin/email/templates", t.admin);
      expect(list.status).toBe(200);
      expect(list.body.items).toHaveLength(8);
      expect(list.body.items.every((i) => !i.customized)).toBe(true);

      const official = await t.call<EmailTemplate>("GET", "/api/v1/admin/email/templates/verify_code/zh", t.admin);
      expect(official.body).toMatchObject({ customized: false, required: ["code"], updatedAtIso: null });
      expect(official.body.subject).toBe("{{site_name}} 验证码：{{code}}");
      expect(official.body.placeholders).toContain("expires_minutes");
      expect((await t.call("GET", "/api/v1/admin/email/templates/nope/zh", t.admin)).status).toBe(404);
      expect((await t.call("GET", "/api/v1/admin/email/templates/verify_code/fr", t.admin)).status).toBe(404);

      const preview = await t.call<PreviewEmailTemplateResponse>("POST", "/api/v1/admin/email/templates/preview", t.admin, {
        event: "verify_code",
        locale: "en",
        subject: "Code for {{site_name}}",
        html: "<p>{{code}} expires in {{expires_minutes}} min ({{oops}})</p>",
      });
      expect(preview.status).toBe(200);
      expect(preview.body.subject).toBe("Code for Tmpl & Co");
      expect(preview.body.html).toBe("<p>428913 expires in 10 min ({{oops}})</p>");
      expect(preview.body.unknown).toEqual(["oops"]);

      const missing = await t.call<{ error: string; missing: string[] }>("PUT", "/api/v1/admin/email/templates/verify_code/en", t.admin, {
        subject: "Your code",
        html: "<p>Welcome to {{site_name}}</p>",
      });
      expect(missing.status).toBe(400);
      expect(missing.body).toMatchObject({ error: "email_template_missing_placeholder", missing: ["code"] });
      const unknown = await t.call<{ error: string }>("PUT", "/api/v1/admin/email/templates/verify_code/en", t.admin, {
        subject: "Your code {{code}}",
        html: "<p>{{code}} {{link}}</p>",
      });
      expect(unknown.body.error).toBe("email_template_unknown_placeholder");

      const saved = await t.call<EmailTemplate>("PUT", "/api/v1/admin/email/templates/verify_code/en", t.admin, {
        subject: "[{{site_name}}] code {{code}}",
        html: "<h1>Hi {{email}}</h1><p>Use <b>{{code}}</b> within {{expires_minutes}} minutes.</p>",
      });
      expect(saved.status).toBe(200);
      expect(saved.body.customized).toBe(true);
      expect(saved.body.updatedAtIso).toBeTruthy();
      expect(saved.body.official.subject).toBe("{{site_name}} verification code: {{code}}");

      // Sign-up codes follow the saved English template; Chinese readers keep the built-in one.
      expect((await t.call("POST", "/api/v1/auth/email-code", undefined, { email: "new<user>@templates.test" })).status).toBe(400);
      expect((await t.call("POST", "/api/v1/auth/email-code", undefined, { email: "newuser@templates.test" }, { "Accept-Language": "en-US" })).status).toBe(
        200,
      );
      const en = t.mails.at(-1)!;
      expect(en.to).toBe("newuser@templates.test");
      expect(en.subject).toMatch(/^\[Tmpl & Co\] code \d{6}$/);
      const code = en.subject.slice(-6);
      expect(en.html).toBe(`<h1>Hi newuser@templates.test</h1><p>Use <b>${code}</b> within 10 minutes.</p>`);
      expect((await t.call("POST", "/api/v1/auth/email-code", undefined, { email: "other@templates.test" }, { "Accept-Language": "zh-CN" })).status).toBe(
        200,
      );
      const zh = t.mails.at(-1)!;
      expect(zh.subject).toMatch(/^Tmpl & Co 验证码：\d{6}$/);
      expect(zh.html).toContain("Tmpl &amp; Co");

      // The admin test mail follows its template too.
      expect((await t.call("PUT", "/api/v1/admin/email/templates/test/en", t.admin, { subject: "Ping from {{site_name}}", html: "<p>pong {{email}}</p>" })).status).toBe(200);
      expect((await t.call("POST", "/api/v1/admin/email/test", t.admin, { to: "ops@templates.test" }, { "Accept-Language": "en" })).status).toBe(200);
      expect(t.mails.at(-1)).toMatchObject({ subject: "Ping from Tmpl & Co", html: "<p>pong ops@templates.test</p>" });

      const after = await t.call<EmailTemplateListResponse>("GET", "/api/v1/admin/email/templates", t.admin);
      expect(after.body.items.filter((i) => i.customized).map((i) => `${i.event}:${i.locale}`).sort()).toEqual(["test:en", "verify_code:en"]);

      const restored = await t.call<EmailTemplate>("DELETE", "/api/v1/admin/email/templates/verify_code/en", t.admin);
      expect(restored.body).toMatchObject({ customized: false, subject: "{{site_name}} verification code: {{code}}" });
      expect((await t.call("POST", "/api/v1/auth/email-code", undefined, { email: "third@templates.test" }, { "Accept-Language": "en" })).status).toBe(200);
      expect(t.mails.at(-1)!.subject).toMatch(/^Tmpl & Co verification code: \d{6}$/);
    } finally {
      await t.store.close();
    }
  });
});
