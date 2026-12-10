import nodemailer from 'nodemailer';

/** Sends one plain-text email; rejects on any SMTP failure. */
export type Mailer = (to: string, subject: string, text: string) => Promise<void>;

export interface SmtpConfig {
  host: string;
  port: number;
  secure: boolean;
  user: string | undefined;
  password: string | undefined;
  from: string;
}

/**
 * Reads SMTP_* and MAIL_FROM. Email is enabled only when SMTP_HOST and MAIL_FROM are both set;
 * otherwise this returns null and every email is recorded as failed. Throws on malformed values.
 */
export function smtpConfigFromEnv(env: NodeJS.ProcessEnv): SmtpConfig | null {
  const host = env['SMTP_HOST'];
  const from = env['MAIL_FROM'];
  if (!host || !from) {
    return null;
  }
  const portText = env['SMTP_PORT'] || '465';
  if (!/^\d{1,5}$/.test(portText) || Number(portText) < 1 || Number(portText) > 65535) {
    throw new Error('SMTP_PORT must be a port number');
  }
  const secureText = env['SMTP_SECURE'] || 'true';
  if (secureText !== 'true' && secureText !== 'false') {
    throw new Error('SMTP_SECURE must be true or false');
  }
  return {
    host,
    port: Number(portText),
    secure: secureText === 'true',
    user: env['SMTP_USER'] || undefined,
    password: env['SMTP_PASSWORD'] || undefined,
    from,
  };
}

export function createSmtpMailer(config: SmtpConfig): Mailer {
  const transport = nodemailer.createTransport({
    host: config.host,
    port: config.port,
    secure: config.secure,
    ...(config.user ? { auth: { user: config.user, pass: config.password ?? '' } } : {}),
    connectionTimeout: 10_000,
    greetingTimeout: 10_000,
    socketTimeout: 10_000,
  });
  return async (to, subject, text) => {
    await transport.sendMail({ from: config.from, to, subject, text });
  };
}
