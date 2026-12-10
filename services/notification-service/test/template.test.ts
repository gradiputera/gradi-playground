import assert from 'node:assert/strict';
import { describe, it } from 'node:test';
import { smtpConfigFromEnv } from '../src/mail/mailer.ts';
import { formatAmount, maskAddress, renderEmail } from '../src/mail/template.ts';

describe('email template', () => {
  it('formats minor units with the currency decimals, without floating point', () => {
    assert.equal(formatAmount(1250, 'USD'), '12.50 USD');
    assert.equal(formatAmount(5, 'EUR'), '0.05 EUR');
    assert.equal(formatAmount(1250, 'JPY'), '1250 JPY');
    assert.equal(formatAmount(1234, 'BHD'), '1.234 BHD');
    assert.equal(formatAmount(100000000, 'USD'), '1000000.00 USD');
  });

  it('renders the fixed success and failure texts with the sandbox footer', () => {
    assert.deepEqual(renderEmail('payment_succeeded', 1250, 'USD'), {
      subject: 'Sandbox payment succeeded',
      text: 'Your sandbox payment of 12.50 USD succeeded.\n\nThis is a sandbox demo from gradi-playground. No real money moved.\n',
    });
    assert.deepEqual(renderEmail('payment_failed', 1250, 'JPY'), {
      subject: 'Sandbox payment failed',
      text: 'Your sandbox payment of 1250 JPY did not go through.\n\nThis is a sandbox demo from gradi-playground. No real money moved.\n',
    });
  });

  it('masks addresses down to the first character and the domain', () => {
    assert.equal(maskAddress('jane.doe@example.com'), 'j***@example.com');
    assert.equal(maskAddress('a@b.co'), 'a***@b.co');
    assert.equal(maskAddress('no-at-sign'), '***');
    assert.equal(maskAddress('@example.com'), '***');
  });
});

describe('smtp configuration', () => {
  it('disables email unless SMTP_HOST and MAIL_FROM are set', () => {
    assert.equal(smtpConfigFromEnv({}), null);
    assert.equal(smtpConfigFromEnv({ SMTP_HOST: 'smtp.example.com' }), null);
    assert.equal(smtpConfigFromEnv({ MAIL_FROM: 'demo <demo@example.com>' }), null);
  });

  it('defaults to implicit TLS on port 465 and reads the optional login', () => {
    assert.deepEqual(smtpConfigFromEnv({ SMTP_HOST: 'smtp.example.com', MAIL_FROM: 'demo@example.com' }), {
      host: 'smtp.example.com',
      port: 465,
      secure: true,
      user: undefined,
      password: undefined,
      from: 'demo@example.com',
    });
    const local = smtpConfigFromEnv({
      SMTP_HOST: '127.0.0.1',
      SMTP_PORT: '54325',
      SMTP_SECURE: 'false',
      SMTP_USER: 'user',
      SMTP_PASSWORD: 'test-only',
      MAIL_FROM: 'demo@example.com',
    });
    assert.equal(local?.port, 54325);
    assert.equal(local?.secure, false);
    assert.equal(local?.user, 'user');
  });

  it('rejects malformed values', () => {
    const base = { SMTP_HOST: 'smtp.example.com', MAIL_FROM: 'demo@example.com' };
    assert.throws(() => smtpConfigFromEnv({ ...base, SMTP_PORT: 'abc' }), /SMTP_PORT/);
    assert.throws(() => smtpConfigFromEnv({ ...base, SMTP_PORT: '70000' }), /SMTP_PORT/);
    assert.throws(() => smtpConfigFromEnv({ ...base, SMTP_SECURE: 'yes' }), /SMTP_SECURE/);
  });
});
