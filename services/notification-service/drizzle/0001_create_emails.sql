CREATE TABLE "emails" (
	"id" uuid PRIMARY KEY DEFAULT gen_random_uuid() NOT NULL,
	"event_id" text NOT NULL,
	"user_id" uuid NOT NULL,
	"recipient" text NOT NULL,
	"template" text NOT NULL,
	"status" text NOT NULL,
	"created_at" timestamp with time zone DEFAULT now() NOT NULL,
	"sent_at" timestamp with time zone,
	CONSTRAINT "emails_event_id_unique" UNIQUE("event_id"),
	CONSTRAINT "emails_template_check" CHECK ("emails"."template" in ('payment_succeeded', 'payment_failed')),
	CONSTRAINT "emails_status_check" CHECK ("emails"."status" in ('pending', 'sent', 'failed', 'capped'))
);
--> statement-breakpoint
CREATE INDEX "emails_user_id_created_at_idx" ON "emails" USING btree ("user_id","created_at");