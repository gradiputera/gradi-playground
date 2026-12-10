import type { Sql } from 'postgres';
import { capReached, type EventStore, type PaymentEventOutcome } from './processor.ts';

// Tables are unqualified: the notification_service role's search_path is the notification schema.

export function createEventStore(sql: Sql): EventStore {
  return {
    async recordPaymentEvent(request) {
      return (await sql.begin(async (tx): Promise<PaymentEventOutcome> => {
        const inserted = await tx`insert into inbox (event_id, event_type)
                                  values (${request.eventId}, ${request.eventType})
                                  on conflict do nothing
                                  returning event_id`;
        if (inserted.length === 0) {
          return { kind: 'duplicate' };
        }
        if (request.recipient === null) {
          return { kind: 'no_recipient' };
        }
        // Serialises the cap check, so concurrent deliveries cannot both take the last slot.
        await tx`select pg_advisory_xact_lock(hashtext('notification-service.email-caps'))`;
        const [counts] = await tx<{ user_today: number; total_today: number }[]>`
          select count(*) filter (where user_id = ${request.userId})::int as user_today,
                 count(*)::int as total_today
            from emails
           where status <> 'capped'
             and created_at >= date_trunc('day', now() at time zone 'utc') at time zone 'utc'`;
        const capped = capReached(counts?.user_today ?? 0, counts?.total_today ?? 0);
        const [row] = await tx<{ id: string }[]>`
          insert into emails (event_id, user_id, recipient, template, status)
          values (${request.eventId}, ${request.userId}, ${request.recipient}, ${request.template},
                  ${capped ? 'capped' : 'pending'})
          returning id`;
        if (!row) {
          throw new Error('email row was not inserted');
        }
        return capped ? { kind: 'capped', emailId: row.id } : { kind: 'send', emailId: row.id };
      })) as PaymentEventOutcome;
    },

    async markEmail(emailId, status) {
      if (status === 'sent') {
        await sql`update emails set status = 'sent', sent_at = now() where id = ${emailId}`;
      } else {
        await sql`update emails set status = 'failed' where id = ${emailId}`;
      }
    },

    async recordNightlyReset(eventId, eventType) {
      return (await sql.begin(async (tx) => {
        const inserted = await tx`insert into inbox (event_id, event_type)
                                  values (${eventId}, ${eventType})
                                  on conflict do nothing
                                  returning event_id`;
        if (inserted.length === 0) {
          return false;
        }
        await tx`delete from emails`;
        return true;
      })) as boolean;
    },

    async recordOnly(eventId, eventType) {
      const inserted = await sql`insert into inbox (event_id, event_type)
                                 values (${eventId}, ${eventType})
                                 on conflict do nothing
                                 returning event_id`;
      return inserted.length > 0;
    },
  };
}
