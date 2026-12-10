import { createJwksVerifier } from './auth/verifier.ts';
import { connectPool, migrateDatabase } from './db/migrate.ts';
import { createEventHandler } from './events/processor.ts';
import { createEventStore } from './events/store.ts';
import { createApp } from './http/app.ts';
import { log } from './log.ts';
import { createSmtpMailer, smtpConfigFromEnv } from './mail/mailer.ts';
import { webhookKey } from './webhooks/signature.ts';

async function main(): Promise<void> {
  const { DATABASE_URL, SUPABASE_URL, WEBHOOK_SECRET } = process.env;
  if (!DATABASE_URL || !SUPABASE_URL || !WEBHOOK_SECRET) {
    throw new Error('DATABASE_URL, SUPABASE_URL and WEBHOOK_SECRET must be set');
  }
  const port = Number(process.env['PORT'] || '80');
  const key = webhookKey(WEBHOOK_SECRET);
  const smtp = smtpConfigFromEnv(process.env);

  const applied = await migrateDatabase(DATABASE_URL);
  log.info('migrations applied', { applied });

  // Email is optional: without SMTP_HOST and MAIL_FROM every email is recorded as failed.
  log.info('email delivery', { enabled: smtp !== null });
  const sql = connectPool(DATABASE_URL);
  const app = createApp({
    verifyToken: createJwksVerifier(SUPABASE_URL),
    webhookKey: key,
    handleEvent: createEventHandler(createEventStore(sql), smtp ? createSmtpMailer(smtp) : null),
  });
  const server = app.listen(port, () => log.info('listening', { port }));
  server.headersTimeout = 10_000;
  server.requestTimeout = 30_000;
  server.keepAliveTimeout = 60_000;

  // Vercel sends SIGTERM and allows 30 seconds; finish in-flight requests within 20.
  process.once('SIGTERM', () => {
    const force = setTimeout(() => process.exit(0), 20_000);
    force.unref();
    server.close(() => {
      void sql.end({ timeout: 5 }).finally(() => {
        log.info('shut down');
        process.exit(0);
      });
    });
    server.closeIdleConnections();
  });
}

main().catch((err: unknown) => {
  log.error('notification-service stopped', { error: err instanceof Error ? err.message : String(err) });
  process.exit(1);
});
