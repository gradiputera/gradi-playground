// The only email this service sends (ADR 0014): fixed text per payment outcome, where the user
// controls nothing but the amount and the currency. No HTML, no links, no free text.

export type TemplateName = 'payment_succeeded' | 'payment_failed';

export interface RenderedEmail {
  subject: string;
  text: string;
}

const FOOTER = 'This is a sandbox demo from gradi-playground. No real money moved.';

/** Number of decimals of an ISO 4217 currency (2 if Intl does not know the code). */
export function currencyDigits(currency: string): number {
  try {
    return new Intl.NumberFormat('en', { style: 'currency', currency }).resolvedOptions().maximumFractionDigits ?? 2;
  } catch {
    return 2;
  }
}

/** Formats integer minor units as "12.50 USD" or "1250 JPY", without floating point. */
export function formatAmount(amountMinor: number, currency: string): string {
  const digits = currencyDigits(currency);
  if (digits === 0) {
    return `${amountMinor} ${currency}`;
  }
  const padded = String(amountMinor).padStart(digits + 1, '0');
  return `${padded.slice(0, -digits)}.${padded.slice(-digits)} ${currency}`;
}

export function renderEmail(template: TemplateName, amountMinor: number, currency: string): RenderedEmail {
  const amount = formatAmount(amountMinor, currency);
  if (template === 'payment_succeeded') {
    return {
      subject: 'Sandbox payment succeeded',
      text: `Your sandbox payment of ${amount} succeeded.\n\n${FOOTER}\n`,
    };
  }
  return {
    subject: 'Sandbox payment failed',
    text: `Your sandbox payment of ${amount} did not go through.\n\n${FOOTER}\n`,
  };
}

/** Masks an address for logs: "jane@example.com" becomes "j***@example.com". */
export function maskAddress(address: string): string {
  const at = address.lastIndexOf('@');
  if (at <= 0 || at === address.length - 1) {
    return '***';
  }
  return `${address[0]}***@${address.slice(at + 1)}`;
}
