package io.github.gradiputera.ledger.http;

import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertNotNull;
import static org.junit.jupiter.api.Assertions.assertTrue;

import io.github.gradiputera.ledger.auth.Identity;
import io.github.gradiputera.ledger.posting.PostingRequest;
import io.github.gradiputera.ledger.posting.PostingResult;
import io.github.gradiputera.ledger.posting.PostingResult.StoredEntry;
import io.github.gradiputera.ledger.posting.PostingRules;
import io.github.gradiputera.ledger.posting.TraceContext;
import io.vertx.core.Future;
import io.vertx.core.Vertx;
import io.vertx.core.buffer.Buffer;
import io.vertx.core.http.HttpMethod;
import io.vertx.core.http.HttpServer;
import io.vertx.core.json.JsonObject;
import io.vertx.ext.web.client.HttpResponse;
import io.vertx.ext.web.client.WebClient;
import java.util.List;
import java.util.UUID;
import java.util.concurrent.atomic.AtomicInteger;
import java.util.concurrent.atomic.AtomicReference;
import org.junit.jupiter.api.AfterAll;
import org.junit.jupiter.api.BeforeAll;
import org.junit.jupiter.api.Test;

class HttpApiTest {

  private static final String GOOD_TOKEN = "good-token";
  private static final String SERVICE_TOKEN = "service-token";
  private static final String PAYMENT = "0b6a4f6e-6d1e-8c3a-9f00-000000000001";
  private static final AtomicInteger REJECTIONS = new AtomicInteger();
  private static final AtomicReference<TraceContext> LAST_TRACE = new AtomicReference<>();

  private static Vertx vertx;
  private static HttpServer server;
  private static WebClient client;

  @BeforeAll
  static void start() {
    vertx = Vertx.vertx();
    // Stand-ins for TokenVerifier, ServiceTokenVerifier and JdbcPostings, which have their own tests.
    server = vertx.createHttpServer()
        .requestHandler(HttpApi.router(vertx,
            token -> GOOD_TOKEN.equals(token)
                ? Future.succeededFuture(new Identity("user-1", true))
                : Future.failedFuture("invalid"),
            REJECTIONS::incrementAndGet,
            token -> SERVICE_TOKEN.equals(token)
                ? Future.succeededFuture(new Identity("6f1c7d0e-0000-4000-8000-000000000001", false))
                : Future.failedFuture("invalid"),
            HttpApiTest::fakePost))
        .listen(0)
        .await();
    client = WebClient.create(vertx);
  }

  /** Repeats (amount 2) answer as already posted; amount 3 fails like a database error. */
  private static Future<PostingResult> fakePost(String userId, PostingRequest request, TraceContext trace) {
    LAST_TRACE.set(trace);
    if (request.amountMinor() == 3) {
      return Future.failedFuture(new IllegalStateException("database down"));
    }
    List<StoredEntry> entries = PostingRules.plan(request).stream()
        .map(p -> new StoredEntry(UUID.randomUUID(), p.kind(), request.currency(), p.lines()))
        .toList();
    boolean created = !entries.isEmpty() && request.amountMinor() != 2;
    return Future.succeededFuture(new PostingResult(created, request.paymentId(), entries));
  }

  @AfterAll
  static void stop() {
    vertx.close().await();
  }

  private static HttpResponse<Buffer> call(HttpMethod method, String path, String token) {
    var request = client.request(method, server.actualPort(), "localhost", path);
    if (token != null) {
      request.putHeader("Authorization", "Bearer " + token);
    }
    return request.send().await();
  }

  private static HttpResponse<Buffer> postPosting(String token, Buffer body) {
    var request = client.post(server.actualPort(), "localhost", "/ledger/postings")
        .putHeader("Content-Type", "application/json")
        .putHeader("traceparent", "00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01")
        .putHeader("baggage", "site=DRC");
    if (token != null) {
      request.putHeader("Authorization", "Bearer " + token);
    }
    return request.sendBuffer(body).await();
  }

  private static JsonObject posting(String scenario, long amount) {
    return new JsonObject()
        .put("payment_id", PAYMENT)
        .put("scenario", scenario)
        .put("amount_minor", amount)
        .put("currency", "USD");
  }

  @Test
  void healthNeedsNoToken() {
    HttpResponse<Buffer> response = call(HttpMethod.GET, "/health", null);
    assertEquals(200, response.statusCode());
    assertEquals("application/json", response.getHeader("Content-Type"));
    assertEquals(new JsonObject().put("status", "ok"), response.bodyAsJsonObject());
  }

  @Test
  void plannedEndpointsRequireTokenThenAnswer501() {
    List<Object[]> endpoints = List.of(
        new Object[] {HttpMethod.GET, "/ledger/journal"},
        new Object[] {HttpMethod.GET, "/ledger/general-ledger"},
        new Object[] {HttpMethod.GET, "/ledger/trial-balance"},
        new Object[] {HttpMethod.POST, "/sandbox/reset"});
    for (Object[] endpoint : endpoints) {
      HttpMethod method = (HttpMethod) endpoint[0];
      String path = (String) endpoint[1];

      HttpResponse<Buffer> anonymous = call(method, path, null);
      assertEquals(401, anonymous.statusCode(), path + " without token");
      assertNotNull(anonymous.getHeader("WWW-Authenticate"), path + " WWW-Authenticate");

      int before = REJECTIONS.get();
      assertEquals(401, call(method, path, "bad-token").statusCode(), path + " with bad token");
      assertTrue(REJECTIONS.get() > before, path + " rejection callback");

      HttpResponse<Buffer> authorized = call(method, path, GOOD_TOKEN);
      assertEquals(501, authorized.statusCode(), path + " with token");
      assertEquals("not_implemented", authorized.bodyAsJsonObject().getString("error"));
    }
  }

  @Test
  void postingsAcceptOnlyServiceTokens() {
    Buffer body = posting("success", 1250).toBuffer();
    HttpResponse<Buffer> anonymous = postPosting(null, body);
    assertEquals(401, anonymous.statusCode());
    assertNotNull(anonymous.getHeader("WWW-Authenticate"));
    assertEquals(401, postPosting(GOOD_TOKEN, body).statusCode(), "Supabase user token");
    assertEquals(401, postPosting("bad-token", body).statusCode());
  }

  @Test
  void postingReturns201WithEntriesAndPassesTraceContext() {
    HttpResponse<Buffer> created = postPosting(SERVICE_TOKEN, posting("timeout", 1250).toBuffer());
    assertEquals(201, created.statusCode());
    assertEquals("application/json", created.getHeader("Content-Type"));
    JsonObject json = created.bodyAsJsonObject();
    assertEquals(PAYMENT, json.getString("payment_id"));
    assertEquals(2, json.getJsonArray("entries").size());
    JsonObject first = json.getJsonArray("entries").getJsonObject(0);
    assertEquals("payment", first.getString("kind"));
    assertEquals("USD", first.getString("currency"));
    assertEquals(new JsonObject().put("account", "1100").put("debit_minor", 1250).put("credit_minor", 0),
        first.getJsonArray("lines").getJsonObject(0));
    assertTrue(LAST_TRACE.get().traceparent().startsWith("00-4bf92f3577b34da6a3ce929d0e0e4736-"));
    assertEquals("DRC", LAST_TRACE.get().site());
  }

  @Test
  void repeatedOrEmptyPostingReturns200() {
    assertEquals(200, postPosting(SERVICE_TOKEN, posting("success", 2).toBuffer()).statusCode(), "repeat");
    HttpResponse<Buffer> declined = postPosting(SERVICE_TOKEN, posting("declined", 1250).toBuffer());
    assertEquals(200, declined.statusCode());
    assertEquals(0, declined.bodyAsJsonObject().getJsonArray("entries").size());
  }

  @Test
  void invalidPostingBodiesAnswer400() {
    for (Buffer body : List.of(
        Buffer.buffer("not json"),
        Buffer.buffer("[1, 2]"),
        Buffer.buffer(""),
        posting("refund", 1250).toBuffer(),
        posting("success", 0).toBuffer(),
        posting("success", 1250).put("extra", 1).toBuffer())) {
      HttpResponse<Buffer> response = postPosting(SERVICE_TOKEN, body);
      assertEquals(400, response.statusCode(), body.toString());
      assertEquals("invalid_request", response.bodyAsJsonObject().getString("error"));
    }
  }

  @Test
  void oversizedBodyIsRefused() {
    Buffer big = Buffer.buffer("{\"pad\":\"" + "x".repeat(20_000) + "\"}");
    assertEquals(413, postPosting(SERVICE_TOKEN, big).statusCode());
  }

  @Test
  void storageFailureAnswers500() {
    HttpResponse<Buffer> response = postPosting(SERVICE_TOKEN, posting("success", 3).toBuffer());
    assertEquals(500, response.statusCode());
    assertEquals("internal_error", response.bodyAsJsonObject().getString("error"));
  }

  @Test
  void unknownRoutesAndMethods() {
    assertEquals(404, call(HttpMethod.GET, "/nope", null).statusCode());
    assertEquals(405, call(HttpMethod.GET, "/ledger/postings", null).statusCode());
  }
}
