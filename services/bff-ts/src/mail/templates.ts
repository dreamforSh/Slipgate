import {
  EMAIL_TEMPLATE_EVENTS,
  EMAIL_TEMPLATE_LOCALES,
  EMAIL_TEMPLATE_PLACEHOLDERS,
  EMAIL_TEMPLATE_REQUIRED,
  renderEmailTemplateText,
  type EmailTemplate,
  type EmailTemplateContent,
  type EmailTemplateEvent,
  type EmailTemplateListItem,
  type EmailTemplateLocale,
} from "@slipgate/contracts";
import type { ControlStore } from "../store/types.ts";
import { renderEmail } from "./layout.ts";

/**
 * Email templates (contracts/email_templates.ts): the built-in subject and HTML of every portal
 * mail, written with `{{placeholders}}`, and the administrator's saved replacements, kept in the
 * `email_templates` document of commerce.portal_settings.
 */

const BLOB_KEY = "email_templates";

interface SavedTemplate extends EmailTemplateContent {
  updatedAtIso: string;
}

const key = (event: EmailTemplateEvent, locale: EmailTemplateLocale) => `${event}:${locale}`;

/** The built-in template of one event and language. */
export function officialEmailTemplate(event: EmailTemplateEvent, locale: EmailTemplateLocale): EmailTemplateContent {
  const zh = locale === "zh";
  const site = "{{site_name}}";
  switch (event) {
    case "verify_code":
      return {
        subject: zh ? "{{site_name}} 验证码：{{code}}" : "{{site_name}} verification code: {{code}}",
        html: renderEmail(
          site,
          zh ? "验证你的邮箱" : "Verify your email",
          [zh ? "请在注册页面输入以下验证码，{{expires_minutes}} 分钟内有效。" : "Enter this code on the sign-up page. It expires in {{expires_minutes}} minutes."],
          undefined,
          "{{code}}",
        ),
      };
    case "bind_email":
      return {
        subject: zh ? "{{site_name}} 绑定邮箱验证码：{{code}}" : "{{site_name}} email binding code: {{code}}",
        html: renderEmail(
          site,
          zh ? "绑定邮箱验证" : "Verify email binding",
          [zh ? "请在个人资料页面输入以下验证码，{{expires_minutes}} 分钟内有效。" : "Enter this code on your profile page. It expires in {{expires_minutes}} minutes."],
          undefined,
          "{{code}}",
        ),
      };
    case "reset_password":
      return {
        subject: zh ? "{{site_name}} 重置密码" : "Reset your {{site_name}} password",
        html: renderEmail(
          site,
          zh ? "重置密码" : "Reset your password",
          [
            zh
              ? "我们收到了重置该账号密码的请求。点击下方按钮设置新密码，链接 {{expires_minutes}} 分钟内有效。"
              : "We received a request to reset your password. Use the button below within {{expires_minutes}} minutes.",
            zh ? "如果不是你本人操作，请忽略这封邮件。" : "If this wasn't you, you can ignore this email.",
          ],
          { label: zh ? "设置新密码" : "Set a new password", url: "{{link}}" },
        ),
      };
    case "test":
      return {
        subject: zh ? "{{site_name}} 测试邮件" : "{{site_name}} test email",
        html: renderEmail(site, zh ? "邮件配置可用" : "Email delivery works", [
          zh ? "这是一封测试邮件，说明 SMTP 配置正确。" : "This test message confirms your SMTP settings are correct.",
        ]),
      };
  }
}

function readSaved(blob: Record<string, unknown> | null): Map<string, SavedTemplate> {
  const out = new Map<string, SavedTemplate>();
  const raw = blob?.templates;
  if (!raw || typeof raw !== "object") return out;
  for (const [k, v] of Object.entries(raw as Record<string, unknown>)) {
    if (!v || typeof v !== "object") continue;
    const t = v as Record<string, unknown>;
    if (typeof t.subject === "string" && typeof t.html === "string" && t.subject && t.html) {
      out.set(k, { subject: t.subject, html: t.html, updatedAtIso: typeof t.updatedAtIso === "string" ? t.updatedAtIso : new Date(0).toISOString() });
    }
  }
  return out;
}

export class EmailTemplates {
  constructor(private readonly store: ControlStore) {}

  private async saved(): Promise<Map<string, SavedTemplate>> {
    return readSaved(await this.store.ops.getBlob(BLOB_KEY));
  }

  async list(): Promise<EmailTemplateListItem[]> {
    const saved = await this.saved();
    return EMAIL_TEMPLATE_EVENTS.flatMap((event) =>
      EMAIL_TEMPLATE_LOCALES.map((locale) => {
        const s = saved.get(key(event, locale));
        return { event, locale, customized: Boolean(s), updatedAtIso: s?.updatedAtIso ?? null };
      }),
    );
  }

  async get(event: EmailTemplateEvent, locale: EmailTemplateLocale): Promise<EmailTemplate> {
    const s = (await this.saved()).get(key(event, locale));
    const official = officialEmailTemplate(event, locale);
    return {
      event,
      locale,
      subject: s?.subject ?? official.subject,
      html: s?.html ?? official.html,
      customized: Boolean(s),
      updatedAtIso: s?.updatedAtIso ?? null,
      placeholders: [...EMAIL_TEMPLATE_PLACEHOLDERS[event]],
      required: [...EMAIL_TEMPLATE_REQUIRED[event]],
      official,
    };
  }

  async save(event: EmailTemplateEvent, locale: EmailTemplateLocale, content: EmailTemplateContent): Promise<EmailTemplate> {
    await this.store.ops.updateBlob(BLOB_KEY, (current) => {
      const templates = { ...((current?.templates as Record<string, unknown> | undefined) ?? {}) };
      templates[key(event, locale)] = { subject: content.subject, html: content.html, updatedAtIso: new Date().toISOString() };
      return { ...(current ?? {}), templates };
    });
    return this.get(event, locale);
  }

  /** Drops the saved template: the built-in one applies again. */
  async restore(event: EmailTemplateEvent, locale: EmailTemplateLocale): Promise<EmailTemplate> {
    await this.store.ops.updateBlob(BLOB_KEY, (current) => {
      const templates = { ...((current?.templates as Record<string, unknown> | undefined) ?? {}) };
      delete templates[key(event, locale)];
      return { ...(current ?? {}), templates };
    });
    return this.get(event, locale);
  }

  /** The mail to send: the saved template (else the built-in one) with the values filled in. */
  async render(event: EmailTemplateEvent, locale: EmailTemplateLocale, values: Record<string, string>): Promise<EmailTemplateContent> {
    const t = await this.get(event, locale);
    return { subject: renderEmailTemplateText(t.subject, values, false), html: renderEmailTemplateText(t.html, values, true) };
  }
}
