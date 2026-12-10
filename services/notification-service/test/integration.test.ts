import assert from 'node:assert/strict';
import { randomUUID } from 'node:crypto';
import type { Server } from 'node:http';
import type { AddressInfo } from 'node:net';
import { after, before, describe, it } from 'node:test';
import { createJwksVerifier } from '../src/auth/verifier.ts';
import { connect, connectPool, migrateDatabase } from '../src/db/migrate.ts';
import { createEventHandler } from '../src/events/processor.ts';
import { createEventStore } from '../src/events/store.ts';
import { createApp } from '../src/http/app.ts';
import { createSmtpMailer } from '../src/mail/mailer.ts';
import { sign, webhookKey } from '../src/webhooks/signature.ts';

// Runs against the local Supabase stack and its Mailpit. Skipped unless
// NOTIFICATION_TEST_DATABASE_URL, NOTIFICATION_TEST_SUPABASE_URL, NOTIFICATION_TEST_SUPABASE_KEY,
// NOTIFICATION_TEST_SMTP_PORT and NOTIFICATION_TEST_MAILPIT_URL are set (the notification-service
// CI workflow sets them).
const databaseUrl = process.env['NOTIFICATION_TEST_DATABASE_URL'] ?? '';
const supabaseUrl = process.env['NOTIFICATION_TEST_SUPABASE_URL'] ?? '';
const supabaseKey = process.env['NOTIFICATION_TEST_SUPABASE_KEY'] ?? '';
const smtpPort = process.env['NOTIFICATION_TEST_SMTP_PORT'] ?? '';
const mailpitUrl = (process.env['NOTIFICATION_TEST_MAILPIT_URL'] ?? '').replace(/\/+$/, '');
const skip =
  databaseUrl === '' || supabaseUrl === '' || supabaseKey === '' || smtpPort === '' || mailpitUrl === ''
    ? 'integration environment not set'
    : false;

const TEST_KEY = webhookKey(`whsec_${Buffer.from('test-only-notification').toString('base64')}`);

describe('local Supabase stack', { skip }, () => {
  it('applies migrations into the notification schema, and a rerun is a no-op', async () => {
    await migrateDatabase(databaseUrl);
    assert.equal(await migrateDatabase(databaseUrl), 0, 'the second run applies nothing');
    const sql = connect(databaseUrl);
    try {
      const [tables] = await sql`select to_regclass('notification.inbox') is not null as inbox,
                                        to_regclass('notification.emails') is not null as emails,
                                        to_regclass('notification.__drizzle_migrations') is not null as history`;
      assert.deepEqual({ ...tables }, { inbox: true, emails: true, history: true });
      const [history] = await sql`select count(*)::int as applied from notification.__drizzle_migrations`;
      assert.equal(history?.['applied'], 2);
    } finally {
      await sql.end({ timeout: 5 });
    }
  });

  it('refuses the role access to other schemas', async () => {
    const sql = connect(databaseUrl);
    try {
      for (const schema of ['account', 'ledger', 'payment', 'reporting']) {
        await assert.rejects(sql.unsafe(`select 1 from ${schema}.any_table`), (err: { code?: string }) => {
          assert.equal(err.code, '42501', `insufficient_privilege on ${schema}`);
          return true;
        });
      }
    } finally {
      await sql.end({ timeout: 5 });
    }
  });

  it('accepts a Supabase guest token through the JWKS', async () => {
    const app = createApp({
      verifyToken: createJwksVerifier(supabaseUrl),
      webhookKey: TEST_KEY,
      handleEvent: async () => ({ status: 204 }),
    });
    const server = app.listen(0);
    await new Promise((resolve) => server.once('listening', resolve));
    const base = `http://127.0.0.1:${(server.address() as AddressInfo).port}`;
    try {
      const anonymous = await fetch(`${base}/sandbox/reset`, { method: 'POST' });
      assert.equal(anonymous.status, 401);

      const signup = await fetch(`${supabaseUrl.replace(/\/+$/, '')}/auth/v1/signup`, {
        method: 'POST',
        headers: { apikey: supabaseKey, 'content-type': 'application/json' },
        body: '{}',
        signal: AbortSignal.timeout(10_000),
      });
      assert.equal(signup.status, 200, 'anonymous sign-in');
      const { access_token: token } = (await signup.json()) as { access_token: string };

      const withGuest = await fetch(`${base}/sandbox/reset`, {
        method: 'POST',
        headers: { Authorization: `Bearer ${token}` },
      });
      assert.equal(withGuest.status, 501);
    } finally {
      server.close();
    }
  });

  describe('event processing with Mailpit', () => {
    const eventIds: string[] = [];
    const userIds: string[] = [];
    const mailpitIds: string[] = [];
    let pool: ReturnType<typeof connectPool>;
    let server: Server;
    let base: string;

    before(async () => {
      await migrateDatabase(databaseUrl);
      pool = connectPool(databaseUrl);
      const app = createApp({
        verifyToken: async () => {
          throw new Error('not used');
        },
        webhookKey: TEST_KEY,
        handleEvent: createEventHandler(
          createEventStore(pool),
          createSmtpMailer({
            host: '127.0.0.1',
            port: Number(smtpPort),
            secure: false,
            user: undefined,
            password: undefined,
            from: 'gradi-playground <sandbox@localhost>',
          }),
        ),
      });
      server = app.listen(0);
      await new Promise((resolve) => server.once('listening', resolve));
      base = `http://127.0.0.1:${(server.address() as AddressInfo).port}`;
    });

    after(async () => {
      server.close();
      // Only the rows and Mailpit messages these tests created.
      if (userIds.length > 0) {
        await pool`delete from emails where user_id in ${pool(userIds)}`;
      }
      if (eventIds.length > 0) {
        await pool`delete from inbox where event_id in ${pool(eventIds)}`;
      }
      await pool.end({ timeout: 5 });
      if (mailpitIds.length > 0) {
        await fetch(`${mailpitUrl}/api/v1/messages`, {
          method: 'DELETE',
          headers: { 'content-type': 'application/json' },
          body: JSON.stringify({ IDs: mailpitIds }),
        });
      }
    });

    function newUser(): string {
      const id = randomUUID();
      userIds.push(id);
      return id;
    }

    function newRecipient(): string {
      return `it-${randomUUID()}@example.com`;
    }

    function payment(userId: string, recipient: string | null, outcome = 'succeeded'): Record<string, unknown> {
      return {
        payment_id: randomUUID(),
        user_id: userId,
        amount_minor: 1250,
        currency: 'USD',
        scenario: outcome === 'succeeded' ? 'success' : 'declined',
        outcome,
        recipient_email: recipient,
      };
    }

    /** Posts a correctly signed CloudEvent and returns the status. */
    async function deliver(type: string, data: Record<string, unknown>, eventId = `it-${randomUUID()}`): Promise<number> {
      eventIds.push(eventId);
      const body = JSON.stringify({
        specversion: '1.0',
        id: eventId,
        source: 'payment-service',
        type,
        time: new Date().toISOString(),
        datacontenttype: 'application/json',
        traceparent: '00-0af7651916cd43dd8448eb211c80319c-b7ad6b7169203331-01',
        site: 'DC',
        data,
      });
      const now = Math.floor(Date.now() / 1000);
      const res = await fetch(`${base}/events`, {
        method: 'POST',
        body,
        headers: {
          'content-type': 'application/cloudevents+json',
          'webhook-id': eventId,
          'webhook-timestamp': String(now),
          'webhook-signature': `v1,${sign(TEST_KEY, eventId, now, body)}`,
        },
      });
      return res.status;
    }

    /** Mailpit messages to one address, waiting up to 3 seconds for the expected count. */
    async function messagesTo(address: string, expected: number): Promise<{ ID: string; Subject: string }[]> {
      let messages: { ID: string; Subject: string }[] = [];
      for (let i = 0; i < 20; i += 1) {
        const res = await fetch(`${mailpitUrl}/api/v1/search?query=${encodeURIComponent(`to:"${address}"`)}`);
        messages = ((await res.json()) as { messages: { ID: string; Subject: string }[] }).messages;
        if (messages.length >= expected) {
          break;
        }
        await new Promise((resolve) => setTimeout(resolve, 150));
      }
      mailpitIds.push(...messages.map((m) => m.ID));
      return messages;
    }

    it('sends one email for a signed payment event, and nothing for a redelivery', async () => {
      const userId = newUser();
      const recipient = newRecipient();
      const eventId = `it-${randomUUID()}`;
      const data = payment(userId, recipient);
      assert.equal(await deliver('payment.succeeded.v1', data, eventId), 204);
      assert.equal(await deliver('payment.succeeded.v1', data, eventId), 204);

      const messages = await messagesTo(recipient, 1);
      assert.equal(messages.length, 1);
      assert.equal(messages[0]?.Subject, 'Sandbox payment succeeded');
      const rows = await pool`select status, sent_at is not null as sent from emails where user_id = ${userId}`;
      assert.deepEqual(
        rows.map((r) => ({ ...r })),
        [{ status: 'sent', sent: true }],
      );
    });

    it('caps the fourth email of one user on the same day', async () => {
      const userId = newUser();
      const recipients = [newRecipient(), newRecipient(), newRecipient(), newRecipient()];
      for (const recipient of recipients) {
        assert.equal(await deliver('payment.failed.v1', payment(userId, recipient, 'failed')), 204);
      }
      const rows = await pool`select status from emails where user_id = ${userId}`;
      assert.deepEqual(rows.map((r) => r['status'] as string).sort(), ['capped', 'sent', 'sent', 'sent']);
      let delivered = 0;
      for (const recipient of recipients.slice(0, 3)) {
        delivered += (await messagesTo(recipient, 1)).length;
      }
      assert.equal(delivered, 3);
      assert.equal((await messagesTo(recipients[3] ?? '', 0)).length, 0, 'the capped email is not sent');
    });

    it('records the event without an email when there is no recipient', async () => {
      const userId = newUser();
      assert.equal(await deliver('payment.succeeded.v1', payment(userId, null)), 204);
      const [row] = await pool`select count(*)::int as n from emails where user_id = ${userId}`;
      assert.equal(row?.['n'], 0);
    });

    it('rejects a signed body that is not an event, and records nothing', async () => {
      const eventId = `it-${randomUUID()}`;
      assert.equal(await deliver('payment.succeeded.v1', { user_id: 'nope' }, eventId), 400);
      const [row] = await pool`select count(*)::int as n from inbox where event_id = ${eventId}`;
      assert.equal(row?.['n'], 0);
    });

    it('deletes every stored email on the nightly reset', async () => {
      const userId = newUser();
      const recipient = newRecipient();
      assert.equal(await deliver('payment.succeeded.v1', payment(userId, recipient)), 204);
      assert.equal((await messagesTo(recipient, 1)).length, 1);
      assert.equal(await deliver('platform.sandbox-nightly-reset.v1', { reset_at: new Date().toISOString() }), 204);
      const [row] = await pool`select count(*)::int as n from emails`;
      assert.equal(row?.['n'], 0);
    });
  });
});
