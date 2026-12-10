-- Outbox (ADR 0005): one row per published event, written in the same transaction as the journal
-- entry it describes. The trigger hands the event to the platform event bus in that transaction,
-- so an entry is never stored without its event, nor an event sent for an entry that was rolled
-- back.

create table outbox (
  id uuid primary key,
  event_type text not null,
  envelope jsonb not null,
  deliveries integer,
  created_at timestamptz not null default now()
);

comment on table outbox is 'Events published by ledger-service (CloudEvents envelopes); id is the event id.';
comment on column outbox.deliveries is 'Number of consumer groups the event was enqueued for.';

-- Publishes in the same transaction as the insert. Personal data never stays in this schema: only
-- a copy of the envelope without data.recipient_email is kept (ledger events carry none today).
create function publish_outbox() returns trigger
language plpgsql
as $$
begin
  new.deliveries := eventbus.publish(new.envelope);
  new.envelope := new.envelope #- '{data,recipient_email}';
  return new;
end;
$$;

create trigger outbox_publish
  before insert on outbox
  for each row execute function publish_outbox();
