import { sql } from 'drizzle-orm';
import { check, index, pgTable, text, timestamp, uuid } from 'drizzle-orm/pg-core';

// Tables live in the notification schema: the notification_service role's search_path. No schema
// is named here, so the generated SQL never tries to create one (the platform layer owns it).

/** Event ids already processed, so a redelivered event never repeats its side effects (ADR 0005). */
export const inbox = pgTable('inbox', {
  eventId: text('event_id').primaryKey(),
  eventType: text('event_type').notNull(),
  receivedAt: timestamp('received_at', { withTimezone: true }).notNull().defaultNow(),
});

/**
 * One row per payment event that named a recipient (ADR 0014). The recipient address is personal
 * data: it is stored only here, and every row is deleted by the nightly sandbox reset.
 */
export const emails = pgTable(
  'emails',
  {
    id: uuid('id').primaryKey().defaultRandom(),
    eventId: text('event_id').notNull().unique(),
    userId: uuid('user_id').notNull(),
    recipient: text('recipient').notNull(),
    template: text('template').notNull(),
    status: text('status').notNull(),
    createdAt: timestamp('created_at', { withTimezone: true }).notNull().defaultNow(),
    sentAt: timestamp('sent_at', { withTimezone: true }),
  },
  (table) => [
    index('emails_user_id_created_at_idx').on(table.userId, table.createdAt),
    check('emails_template_check', sql`${table.template} in ('payment_succeeded', 'payment_failed')`),
    check('emails_status_check', sql`${table.status} in ('pending', 'sent', 'failed', 'capped')`),
  ],
);
