package io.github.gradiputera.ledger.posting;

import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertThrows;
import static org.junit.jupiter.api.Assertions.assertTrue;

import io.github.gradiputera.ledger.posting.PostingResult.StoredEntry;
import io.github.gradiputera.ledger.posting.PostingRules.Line;
import io.github.gradiputera.ledger.posting.PostingRules.PlannedEntry;
import io.vertx.core.json.JsonObject;
import java.time.Instant;
import java.util.List;
import java.util.Set;
import java.util.UUID;
import org.junit.jupiter.api.Test;

class PostingRulesTest {

  private static final UUID PAYMENT = UUID.fromString("0b6a4f6e-6d1e-8c3a-9f00-000000000001");

  private static PostingRequest request(String scenario, long amount) {
    return new PostingRequest(PAYMENT, scenario, amount, "USD");
  }

  private static JsonObject body() {
    return new JsonObject()
        .put("payment_id", PAYMENT.toString())
        .put("scenario", "success")
        .put("amount_minor", 1250)
        .put("currency", "USD");
  }

  @Test
  void successPostsSettlementAndFeeLines() {
    List<PlannedEntry> plan = PostingRules.plan(request("success", 1250));
    assertEquals(1, plan.size());
    PlannedEntry entry = plan.get(0);
    assertEquals("payment", entry.kind());
    assertEquals("payment:" + PAYMENT, entry.idempotencyKey());
    assertEquals(List.of(
        new Line("1100", 1250, 0),
        new Line("2000", 0, 1250),
        new Line("5000", 37, 0),
        new Line("4000", 0, 37)), entry.lines());
  }

  @Test
  void zeroFeeLeavesOutFeeLines() {
    assertEquals(0, PostingRules.feeMinor(33));
    assertEquals(1, PostingRules.feeMinor(34));
    assertEquals(2, PostingRules.plan(request("success", 33)).get(0).lines().size());
  }

  @Test
  void timeoutPostsThenReversesToZero() {
    List<PlannedEntry> plan = PostingRules.plan(request("timeout", 1000));
    assertEquals(List.of("payment", "reversal"), plan.stream().map(PlannedEntry::kind).toList());
    assertEquals("reversal:" + PAYMENT, plan.get(1).idempotencyKey());
    List<Line> payment = plan.get(0).lines();
    List<Line> reversal = plan.get(1).lines();
    assertEquals(payment.size(), reversal.size());
    for (int i = 0; i < payment.size(); i++) {
      assertEquals(payment.get(i).account(), reversal.get(i).account());
      assertEquals(payment.get(i).debitMinor(), reversal.get(i).creditMinor());
      assertEquals(payment.get(i).creditMinor(), reversal.get(i).debitMinor());
    }
  }

  @Test
  void declinedAndInsufficientFundsPostNothing() {
    assertTrue(PostingRules.plan(request("declined", 1000)).isEmpty());
    assertTrue(PostingRules.plan(request("insufficient_funds", 1000)).isEmpty());
  }

  @Test
  void everyPlannedEntryBalances() {
    for (String scenario : PostingRequest.SCENARIOS) {
      for (long amount : new long[] {1, 33, 34, 1250, 100_000_000L}) {
        for (PlannedEntry entry : PostingRules.plan(request(scenario, amount))) {
          long debits = entry.lines().stream().mapToLong(Line::debitMinor).sum();
          long credits = entry.lines().stream().mapToLong(Line::creditMinor).sum();
          assertEquals(debits, credits, scenario + " " + amount);
          entry.lines().forEach(l -> assertTrue((l.debitMinor() > 0) != (l.creditMinor() > 0)));
        }
      }
    }
  }

  @Test
  void parsesValidRequest() {
    PostingRequest parsed = PostingRequest.parse(body());
    assertEquals(request("success", 1250), parsed);
    assertEquals(1, PostingRequest.parse(body().put("amount_minor", 1.0)).amountMinor());
  }

  @Test
  void rejectsInvalidRequests() {
    List<JsonObject> invalid = List.of(
        body().put("extra", true),
        body().put("payment_id", "not-a-uuid"),
        body().put("payment_id", 42),
        body().put("scenario", "refund"),
        body().put("amount_minor", 0),
        body().put("amount_minor", 100_000_001L),
        body().put("amount_minor", 1.5),
        body().put("amount_minor", "1250"),
        body().put("currency", "usd"),
        body().put("currency", "USDX"));
    for (JsonObject b : invalid) {
      assertThrows(IllegalArgumentException.class, () -> PostingRequest.parse(b), b.encode());
    }
    for (String field : List.of("payment_id", "scenario", "amount_minor", "currency")) {
      JsonObject b = body();
      b.remove(field);
      assertThrows(IllegalArgumentException.class, () -> PostingRequest.parse(b), "missing " + field);
    }
    assertThrows(IllegalArgumentException.class, () -> PostingRequest.parse(null));
  }

  @Test
  void traceContextKeepsTraceIdWithNewSpan() {
    String incoming = "00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01";
    TraceContext trace = TraceContext.from(incoming, null);
    assertTrue(trace.traceparent().startsWith("00-4bf92f3577b34da6a3ce929d0e0e4736-"));
    assertTrue(trace.traceparent().endsWith("-01"));
    assertTrue(!trace.traceparent().equals(incoming), "new span id");
    assertEquals("DC", trace.site());
  }

  @Test
  void traceContextStartsNewTraceForInvalidHeader() {
    String pattern = "^00-[0-9a-f]{32}-[0-9a-f]{16}-01$";
    for (String bad : new String[] {null, "", "garbage", "00-" + "0".repeat(32) + "-00f067aa0ba902b7-01",
        "01-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01"}) {
      String traceparent = TraceContext.from(bad, null).traceparent();
      assertTrue(traceparent.matches(pattern), String.valueOf(bad));
      assertTrue(!traceparent.startsWith("00-" + "0".repeat(32)));
    }
  }

  @Test
  void siteComesFromBaggage() {
    assertEquals("DRC", TraceContext.siteFrom("site=DRC"));
    assertEquals("DRC", TraceContext.siteFrom("user=x, site = DRC;prop=1"));
    assertEquals("DC", TraceContext.siteFrom("site=DC"));
    assertEquals("DC", TraceContext.siteFrom("othersite=DRC"));
    assertEquals("DC", TraceContext.siteFrom(null));
  }

  @Test
  void envelopeMatchesTheEventContract() {
    StoredEntry entry = new StoredEntry(UUID.randomUUID(), "payment", "USD",
        PostingRules.plan(request("success", 1250)).get(0).lines());
    UUID eventId = UUID.randomUUID();
    JsonObject envelope = EntryPostedEvent.envelope(eventId, entry, PAYMENT,
        TraceContext.from(null, "site=DRC"), Instant.parse("2026-11-23T10:00:00.123456Z"));
    assertEquals(Set.of("specversion", "id", "source", "type", "time", "datacontenttype", "traceparent", "site", "data"),
        envelope.fieldNames());
    assertEquals("1.0", envelope.getString("specversion"));
    assertEquals(eventId.toString(), envelope.getString("id"));
    assertEquals("ledger-service", envelope.getString("source"));
    assertEquals("ledger.entry-posted.v1", envelope.getString("type"));
    assertEquals("2026-11-23T10:00:00.123Z", envelope.getString("time"));
    assertEquals("application/json", envelope.getString("datacontenttype"));
    assertEquals("DRC", envelope.getString("site"));
    JsonObject data = envelope.getJsonObject("data");
    assertEquals(Set.of("entry_id", "payment_id", "lines"), data.fieldNames());
    assertEquals(PAYMENT.toString(), data.getString("payment_id"));
    assertEquals(new JsonObject().put("account", "1100").put("debit_minor", 1250L).put("credit_minor", 0L),
        data.getJsonArray("lines").getJsonObject(0));
  }
}
