drop trigger if exists outbox_publish on outbox;
drop function if exists publish_outbox();
drop table if exists outbox;
