import { log } from '../log.ts';
import type { Mailer } from '../mail/mailer.ts';
import { maskAddress, renderEmail, type TemplateName } from '../mail/template.ts';

// Event processing after the webhook signature check (ADR 0005, ADR 0014). Every verified event is
// recorded in the inbox first, so a redelivery never repeats its side effects; an email is sent only
// after the inbox row is committed, so it goes out at most once.

/** Emails per user per UTC day, and for the whole service per UTC day (well under Gmail's limit). */
export const USER_DAILY_CAP = 3;
export const GLOBAL_DAILY_CAP = 100;

export function capReached(userSentToday: number, totalSentToday: number): boolean {
  return userSentToday >= USER_DAILY_CAP || totalSentToday >= GLOBAL_DAILY_CAP;
}

export interface PaymentEmailRequest {
  eventId: string;
  eventType: string;
  userId: string;
  recipient: string | null;
  template: TemplateName;
}

export type PaymentEventOutcome =
  | { kind: 'duplicate' }
  | { kind: 'no_recipient' }
  | { kind: 'capped'; emailId: string }
  | { kind: 'send'; emailId: string };

/** The database side, one transaction per method. */
export interface EventStore {
  /** Inbox row, then (with a recipient) the cap check and an email row: pending or capped. */
  recordPaymentEvent(request: PaymentEmailRequest): Promise<PaymentEventOutcome>;
  /** Records the outcome of a send attempt. */
  markEmail(emailId: string, status: 'sent' | 'failed'): Promise<void>;
  /** Inbox row, then (if new) deletes every stored email. Returns false for a duplicate. */
  recordNightlyReset(eventId: string, eventType: string): Promise<boolean>;
  /** Inbox row only. Returns false for a duplicate. */
  recordOnly(eventId: string, eventType: string): Promise<boolean>;
}

export interface EventResult {
  status: 204 | 400;
}

export type EventHandler = (body: string) => Promise<EventResult>;

const PAYMENT_TEMPLATES: Record<string, TemplateName> = {
  'payment.succeeded.v1': 'payment_succeeded',
  'payment.failed.v1': 'payment_failed',
};

const UUID = /^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$/i;

interface PaymentData {
  userId: string;
  amountMinor: number;
  currency: string;
  recipient: string | null;
}

function isObject(value: unknown): value is Record<string, unknown> {
  return typeof value === 'object' && value !== null && !Array.isArray(value);
}

function paymentData(data: unknown): PaymentData | null {
  if (!isObject(data)) {
    return null;
  }
  const { user_id: userId, amount_minor: amountMinor, currency, recipient_email: recipient } = data;
  if (typeof userId !== 'string' || !UUID.test(userId)) {
    return null;
  }
  if (typeof amountMinor !== 'number' || !Number.isSafeInteger(amountMinor) || amountMinor < 1) {
    return null;
  }
  if (typeof currency !== 'string' || !/^[A-Z]{3}$/.test(currency)) {
    return null;
  }
  if (recipient !== undefined && recipient !== null && (typeof recipient !== 'string' || recipient.length > 254)) {
    return null;
  }
  return { userId, amountMinor, currency, recipient: typeof recipient === 'string' && recipient !== '' ? recipient : null };
}

export function createEventHandler(store: EventStore, mailer: Mailer | null): EventHandler {
  return async (body) => {
    let event: unknown;
    try {
      event = JSON.parse(body);
    } catch {
      return { status: 400 };
    }
    if (!isObject(event) || typeof event['id'] !== 'string' || event['id'] === '' || typeof event['type'] !== 'string') {
      return { status: 400 };
    }
    const eventId = event['id'];
    const eventType = event['type'];

    const template = PAYMENT_TEMPLATES[eventType];
    if (template) {
      const data = paymentData(event['data']);
      if (!data) {
        return { status: 400 };
      }
      const outcome = await store.recordPaymentEvent({
        eventId,
        eventType,
        userId: data.userId,
        recipient: data.recipient,
        template,
      });
      if (outcome.kind === 'capped') {
        log.warn('email capped', { template });
      } else if (outcome.kind === 'send' && data.recipient) {
        await send(store, mailer, outcome.emailId, template, data, data.recipient);
      }
      return { status: 204 };
    }

    if (eventType === 'platform.sandbox-nightly-reset.v1') {
      if (await store.recordNightlyReset(eventId, eventType)) {
        log.info('stored emails deleted', { reason: 'nightly reset' });
      }
      return { status: 204 };
    }

    await store.recordOnly(eventId, eventType);
    return { status: 204 };
  };
}

async function send(
  store: EventStore,
  mailer: Mailer | null,
  emailId: string,
  template: TemplateName,
  data: PaymentData,
  recipient: string,
): Promise<void> {
  if (!mailer) {
    log.warn('email not sent', { template, reason: 'smtp not configured' });
    await store.markEmail(emailId, 'failed');
    return;
  }
  const email = renderEmail(template, data.amountMinor, data.currency);
  try {
    await mailer(recipient, email.subject, email.text);
  } catch (err) {
    // An email failure is its own failure: the payment outcome never changes (ADR 0014).
    // Only the error code: SMTP replies can quote the recipient address.
    const code = (err as { code?: unknown } | null)?.code;
    log.error('email failed', {
      template,
      to: maskAddress(recipient),
      error: typeof code === 'string' ? code : 'unknown',
    });
    await store.markEmail(emailId, 'failed');
    return;
  }
  log.info('email sent', { template, to: maskAddress(recipient) });
  await store.markEmail(emailId, 'sent');
}
