import assert from 'node:assert/strict';
import { describe, it } from 'node:test';
import {
  capReached,
  createEventHandler,
  type EventStore,
  type PaymentEmailRequest,
  type PaymentEventOutcome,
} from '../src/events/processor.ts';
import type { Mailer } from '../src/mail/mailer.ts';

const USER = '6f1c2b4e-8a3d-4f5e-9b6a-1c2d3e4f5a6b';

function paymentEvent(overrides: { id?: string; type?: string; data?: Record<string, unknown> } = {}): string {
  return JSON.stringify({
    specversion: '1.0',
    id: overrides.id ?? 'evt-1',
    source: 'payment-service',
    type: overrides.type ?? 'payment.succeeded.v1',
    time: '2026-11-23T10:00:00Z',
    datacontenttype: 'application/json',
    traceparent: '00-0af7651916cd43dd8448eb211c80319c-b7ad6b7169203331-01',
    site: 'DC',
    data: {
      payment_id: 'pay-1',
      user_id: USER,
      amount_minor: 1250,
      currency: 'USD',
      scenario: 'success',
      outcome: 'succeeded',
      recipient_email: 'jane@example.com',
      ...overrides.data,
    },
  });
}

/** An in-memory store with the same semantics as the database one. */
class FakeStore implements EventStore {
  inbox = new Set<string>();
  emails: { id: string; userId: string; status: string }[] = [];
  requests: PaymentEmailRequest[] = [];
  resets = 0;

  async recordPaymentEvent(request: PaymentEmailRequest): Promise<PaymentEventOutcome> {
    if (this.inbox.has(request.eventId)) {
      return { kind: 'duplicate' };
    }
    this.inbox.add(request.eventId);
    this.requests.push(request);
    if (request.recipient === null) {
      return { kind: 'no_recipient' };
    }
    const counted = this.emails.filter((e) => e.status !== 'capped');
    const capped = capReached(counted.filter((e) => e.userId === request.userId).length, counted.length);
    const id = `email-${this.emails.length + 1}`;
    this.emails.push({ id, userId: request.userId, status: capped ? 'capped' : 'pending' });
    return capped ? { kind: 'capped', emailId: id } : { kind: 'send', emailId: id };
  }

  async markEmail(emailId: string, status: 'sent' | 'failed'): Promise<void> {
    const email = this.emails.find((e) => e.id === emailId);
    assert.ok(email, 'marks an existing email');
    email.status = status;
  }

  async recordNightlyReset(eventId: string): Promise<boolean> {
    if (this.inbox.has(eventId)) {
      return false;
    }
    this.inbox.add(eventId);
    this.emails = [];
    this.resets += 1;
    return true;
  }

  async recordOnly(eventId: string): Promise<boolean> {
    if (this.inbox.has(eventId)) {
      return false;
    }
    this.inbox.add(eventId);
    return true;
  }
}

function recordingMailer(): { mailer: Mailer; sent: { to: string; subject: string; text: string }[] } {
  const sent: { to: string; subject: string; text: string }[] = [];
  return {
    sent,
    mailer: async (to, subject, text) => {
      sent.push({ to, subject, text });
    },
  };
}

describe('daily caps', () => {
  it('allows 3 emails per user and 100 in total per day', () => {
    assert.equal(capReached(2, 99), false);
    assert.equal(capReached(3, 3), true);
    assert.equal(capReached(0, 100), true);
  });
});

describe('event processing', () => {
  it('sends the success template once, and a redelivery sends nothing', async () => {
    const store = new FakeStore();
    const { mailer, sent } = recordingMailer();
    const handle = createEventHandler(store, mailer);

    assert.deepEqual(await handle(paymentEvent()), { status: 204 });
    assert.deepEqual(await handle(paymentEvent()), { status: 204 });

    assert.equal(sent.length, 1);
    assert.equal(sent[0]?.to, 'jane@example.com');
    assert.equal(sent[0]?.subject, 'Sandbox payment succeeded');
    assert.match(sent[0]?.text ?? '', /12\.50 USD succeeded/);
    assert.deepEqual(store.emails, [{ id: 'email-1', userId: USER, status: 'sent' }]);
  });

  it('uses the failure template for payment.failed.v1', async () => {
    const store = new FakeStore();
    const { mailer, sent } = recordingMailer();
    await createEventHandler(store, mailer)(
      paymentEvent({ type: 'payment.failed.v1', data: { scenario: 'declined', outcome: 'failed' } }),
    );
    assert.equal(sent[0]?.subject, 'Sandbox payment failed');
    assert.equal(store.requests[0]?.template, 'payment_failed');
  });

  it('records the event but sends nothing without a recipient', async () => {
    const store = new FakeStore();
    const { mailer, sent } = recordingMailer();
    const handle = createEventHandler(store, mailer);
    assert.deepEqual(await handle(paymentEvent({ data: { recipient_email: null } })), { status: 204 });
    assert.deepEqual(await handle(paymentEvent({ id: 'evt-2', data: { recipient_email: undefined } })), {
      status: 204,
    });
    assert.equal(sent.length, 0);
    assert.equal(store.inbox.size, 2);
    assert.equal(store.emails.length, 0);
  });

  it('caps the fourth email of a user on one day', async () => {
    const store = new FakeStore();
    const { mailer, sent } = recordingMailer();
    const handle = createEventHandler(store, mailer);
    for (const id of ['evt-1', 'evt-2', 'evt-3', 'evt-4']) {
      assert.deepEqual(await handle(paymentEvent({ id })), { status: 204 });
    }
    assert.equal(sent.length, 3);
    assert.deepEqual(
      store.emails.map((e) => e.status),
      ['sent', 'sent', 'sent', 'capped'],
    );
  });

  it('records an SMTP failure and still acknowledges the event', async () => {
    const store = new FakeStore();
    const failing: Mailer = async () => {
      throw Object.assign(new Error('Recipient address rejected: jane@example.com'), { code: 'EENVELOPE' });
    };
    assert.deepEqual(await createEventHandler(store, failing)(paymentEvent()), { status: 204 });
    assert.equal(store.emails[0]?.status, 'failed');
  });

  it('records email as failed when SMTP is not configured', async () => {
    const store = new FakeStore();
    assert.deepEqual(await createEventHandler(store, null)(paymentEvent()), { status: 204 });
    assert.equal(store.emails[0]?.status, 'failed');
  });

  it('deletes stored emails on the nightly reset, once', async () => {
    const store = new FakeStore();
    const { mailer } = recordingMailer();
    const handle = createEventHandler(store, mailer);
    await handle(paymentEvent());
    const reset = JSON.stringify({ specversion: '1.0', id: 'reset-1', type: 'platform.sandbox-nightly-reset.v1' });
    assert.deepEqual(await handle(reset), { status: 204 });
    assert.deepEqual(await handle(reset), { status: 204 });
    assert.equal(store.emails.length, 0);
    assert.equal(store.resets, 1);
  });

  it('acknowledges other event types through the inbox only', async () => {
    const store = new FakeStore();
    const { mailer, sent } = recordingMailer();
    const body = JSON.stringify({ id: 'evt-9', type: 'ledger.entry-posted.v1', data: {} });
    assert.deepEqual(await createEventHandler(store, mailer)(body), { status: 204 });
    assert.ok(store.inbox.has('evt-9'));
    assert.equal(sent.length, 0);
  });

  it('rejects bodies that are not well-formed events, before the inbox', async () => {
    const store = new FakeStore();
    const handle = createEventHandler(store, recordingMailer().mailer);
    const invalid = [
      'not json',
      '[]',
      JSON.stringify({ type: 'payment.succeeded.v1' }),
      JSON.stringify({ id: '', type: 'payment.succeeded.v1' }),
      JSON.stringify({ id: 'evt-1' }),
      paymentEvent({ data: { user_id: 'not-a-uuid' } }),
      paymentEvent({ data: { amount_minor: 12.5 } }),
      paymentEvent({ data: { amount_minor: 0 } }),
      paymentEvent({ data: { currency: 'usd' } }),
      paymentEvent({ data: { recipient_email: 42 } }),
      JSON.stringify({ id: 'evt-1', type: 'payment.succeeded.v1' }),
    ];
    for (const body of invalid) {
      assert.deepEqual(await handle(body), { status: 400 }, body);
    }
    assert.equal(store.inbox.size, 0);
  });
});
