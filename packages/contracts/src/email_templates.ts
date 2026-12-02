import { z } from "zod";

/**
 * Editable email templates (sub2api parity): the subject and HTML body of each mail the portal
 * sends, per event and language, with `{{placeholder}}` variables. A saved template replaces the
 * built-in one for that event and language; restoring drops it again. Values are HTML-escaped
 * into the body and inserted as plain text into the subject. Pure ESM/Zod leaf module.
 */

export const EmailTemplateEventSchema = z.enum(["verify_code", "bind_email", "reset_password", "test"]);
export type EmailTemplateEvent = z.infer<typeof EmailTemplateEventSchema>;
export const EMAIL_TEMPLATE_EVENTS = EmailTemplateEventSchema.options;

export const EmailTemplateLocaleSchema = z.enum(["zh", "en"]);
export type EmailTemplateLocale = z.infer<typeof EmailTemplateLocaleSchema>;
export const EMAIL_TEMPLATE_LOCALES = EmailTemplateLocaleSchema.options;

/** Variables each event offers. */
export const EMAIL_TEMPLATE_PLACEHOLDERS: Record<EmailTemplateEvent, readonly string[]> = {
  verify_code: ["site_name", "email", "code", "expires_minutes"],
  bind_email: ["site_name", "email", "code", "expires_minutes"],
  reset_password: ["site_name", "email", "link", "expires_minutes"],
  test: ["site_name", "email"],
};

/** Variables the body must keep, or the mail would be useless (no code, no link). */
export const EMAIL_TEMPLATE_REQUIRED: Record<EmailTemplateEvent, readonly string[]> = {
  verify_code: ["code"],
  bind_email: ["code"],
  reset_password: ["link"],
  test: [],
};

/** Example values the console preview uses. */
export const EMAIL_TEMPLATE_SAMPLE_VALUES: Record<string, string> = {
  site_name: "Slipgate",
  email: "alice@example.com",
  code: "428913",
  expires_minutes: "10",
  link: "https://example.com/reset-password?token=0123456789abcdef",
};

export const EMAIL_TEMPLATE_SUBJECT_MAX = 300;
export const EMAIL_TEMPLATE_HTML_MAX = 100_000;

const PLACEHOLDER_RE = /\{\{\s*([a-z_][a-z0-9_]*)\s*\}\}/gi;

function escapeHtml(text: string): string {
  return text.replace(/[&<>"']/g, (ch) => ({ "&": "&amp;", "<": "&lt;", ">": "&gt;", '"': "&quot;", "'": "&#39;" })[ch]!);
}

/** Placeholder names used in a text (lower-cased, de-duplicated, in order). */
export function emailTemplatePlaceholdersIn(text: string): string[] {
  const out: string[] = [];
  for (const m of text.matchAll(PLACEHOLDER_RE)) {
    const name = m[1]!.toLowerCase();
    if (!out.includes(name)) out.push(name);
  }
  return out;
}

/**
 * Fills `{{name}}` placeholders. With `html`, values are HTML-escaped (a recipient address or a
 * site name can't inject markup); unknown placeholders are left as written.
 */
export function renderEmailTemplateText(text: string, values: Record<string, string>, html: boolean): string {
  return text.replace(PLACEHOLDER_RE, (whole, rawName: string) => {
    const value = values[rawName.toLowerCase()];
    if (value === undefined) return whole;
    return html ? escapeHtml(value) : value.replace(/[\r\n]+/g, " ");
  });
}

/** Problems with a template: required variables missing, and variables the event doesn't offer. */
export function emailTemplateIssues(event: EmailTemplateEvent, subject: string, html: string): { missing: string[]; unknown: string[] } {
  const used = new Set([...emailTemplatePlaceholdersIn(subject), ...emailTemplatePlaceholdersIn(html)]);
  const offered = EMAIL_TEMPLATE_PLACEHOLDERS[event];
  const inBody = new Set(emailTemplatePlaceholdersIn(html));
  return {
    missing: EMAIL_TEMPLATE_REQUIRED[event].filter((name) => !inBody.has(name)),
    unknown: [...used].filter((name) => !offered.includes(name)),
  };
}

export const EmailTemplateContentSchema = z.object({
  subject: z.string().trim().min(1).max(EMAIL_TEMPLATE_SUBJECT_MAX),
  html: z.string().min(1).max(EMAIL_TEMPLATE_HTML_MAX),
});
export type EmailTemplateContent = z.infer<typeof EmailTemplateContentSchema>;

/** One event and language as the console edits it. */
export const EmailTemplateSchema = EmailTemplateContentSchema.extend({
  event: EmailTemplateEventSchema,
  locale: EmailTemplateLocaleSchema,
  /** A saved template replaces the built-in one. */
  customized: z.boolean(),
  updatedAtIso: z.string().nullable(),
  placeholders: z.array(z.string()),
  required: z.array(z.string()),
  /** The built-in template (what restoring brings back). */
  official: EmailTemplateContentSchema,
});
export type EmailTemplate = z.infer<typeof EmailTemplateSchema>;

export const EmailTemplateListItemSchema = z.object({
  event: EmailTemplateEventSchema,
  locale: EmailTemplateLocaleSchema,
  customized: z.boolean(),
  updatedAtIso: z.string().nullable(),
});
export type EmailTemplateListItem = z.infer<typeof EmailTemplateListItemSchema>;

export const EmailTemplateListResponseSchema = z.object({ items: z.array(EmailTemplateListItemSchema) });
export type EmailTemplateListResponse = z.infer<typeof EmailTemplateListResponseSchema>;

export const UpdateEmailTemplateRequestSchema = EmailTemplateContentSchema;
export type UpdateEmailTemplateRequest = z.infer<typeof UpdateEmailTemplateRequestSchema>;

export const PreviewEmailTemplateRequestSchema = EmailTemplateContentSchema.extend({
  event: EmailTemplateEventSchema,
  locale: EmailTemplateLocaleSchema,
});
export type PreviewEmailTemplateRequest = z.infer<typeof PreviewEmailTemplateRequestSchema>;

export const PreviewEmailTemplateResponseSchema = EmailTemplateContentSchema.extend({
  /** Placeholders the event doesn't offer (left as written). */
  unknown: z.array(z.string()),
  missing: z.array(z.string()),
});
export type PreviewEmailTemplateResponse = z.infer<typeof PreviewEmailTemplateResponseSchema>;
