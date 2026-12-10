-- Transactional outbox (ADR 0005). Inserting a row publishes the event through the platform's
-- eventbus.publish in the same transaction, so the payment and its event commit or roll back
-- together. Personal data leaves the schema with the event: the stored copy has no
-- data.recipient_email.
create table outbox (
  id uuid primary key,
  event_type text not null,
  envelope jsonb not null,
  deliveries integer,
  created_at timestamptz not null default now()
);

comment on column outbox.id is 'The CloudEvents id of the event.';
comment on column outbox.deliveries is 'Number of consumer groups the event was enqueued for.';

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
