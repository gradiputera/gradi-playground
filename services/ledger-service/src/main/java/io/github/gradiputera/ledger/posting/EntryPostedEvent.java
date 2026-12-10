package io.github.gradiputera.ledger.posting;

import io.github.gradiputera.ledger.posting.PostingResult.StoredEntry;
import io.vertx.core.json.JsonObject;
import java.time.Instant;
import java.time.temporal.ChronoUnit;
import java.util.UUID;

/**
 * Builds the {@code ledger.entry-posted.v1} CloudEvents envelope
 * (contracts/events/ledger.entry-posted.v1.json): one event per stored journal entry.
 */
public final class EntryPostedEvent {

  public static final String TYPE = "ledger.entry-posted.v1";
  static final String SOURCE = "ledger-service";

  private EntryPostedEvent() {}

  public static JsonObject envelope(UUID eventId, StoredEntry entry, UUID paymentId, TraceContext trace, Instant time) {
    return new JsonObject()
        .put("specversion", "1.0")
        .put("id", eventId.toString())
        .put("source", SOURCE)
        .put("type", TYPE)
        .put("time", time.truncatedTo(ChronoUnit.MILLIS).toString())
        .put("datacontenttype", "application/json")
        .put("traceparent", trace.traceparent())
        .put("site", trace.site())
        .put("data", new JsonObject()
            .put("entry_id", entry.id().toString())
            .put("payment_id", paymentId.toString())
            .put("lines", PostingResult.linesJson(entry.lines())));
  }
}
