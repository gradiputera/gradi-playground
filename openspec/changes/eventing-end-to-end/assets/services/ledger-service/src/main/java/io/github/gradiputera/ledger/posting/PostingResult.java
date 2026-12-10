package io.github.gradiputera.ledger.posting;

import io.github.gradiputera.ledger.posting.PostingRules.Line;
import io.vertx.core.json.JsonArray;
import io.vertx.core.json.JsonObject;
import java.util.List;
import java.util.UUID;

/**
 * The entries a posting request produced. {@code created} is false when the request repeated an
 * earlier one (or needed no entry), so the handler answers 200 instead of 201.
 */
public record PostingResult(boolean created, UUID paymentId, List<StoredEntry> entries) {

  /** A stored journal entry and its lines, in line order. */
  public record StoredEntry(UUID id, String kind, String currency, List<Line> lines) {}

  public JsonObject toJson() {
    JsonArray entriesJson = new JsonArray();
    for (StoredEntry entry : entries) {
      entriesJson.add(new JsonObject()
          .put("id", entry.id().toString())
          .put("kind", entry.kind())
          .put("currency", entry.currency())
          .put("lines", linesJson(entry.lines())));
    }
    return new JsonObject().put("payment_id", paymentId.toString()).put("entries", entriesJson);
  }

  static JsonArray linesJson(List<Line> lines) {
    JsonArray array = new JsonArray();
    for (Line line : lines) {
      array.add(new JsonObject()
          .put("account", line.account())
          .put("debit_minor", line.debitMinor())
          .put("credit_minor", line.creditMinor()));
    }
    return array;
  }
}
