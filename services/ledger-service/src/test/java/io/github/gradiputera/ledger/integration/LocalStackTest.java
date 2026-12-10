package io.github.gradiputera.ledger.integration;

import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertFalse;
import static org.junit.jupiter.api.Assertions.assertThrows;
import static org.junit.jupiter.api.Assertions.assertTrue;
import static org.junit.jupiter.api.Assumptions.assumeTrue;

import io.github.gradiputera.ledger.auth.JwksLoader;
import io.github.gradiputera.ledger.auth.ServiceTokenVerifier;
import io.github.gradiputera.ledger.auth.TokenVerifier;
import io.github.gradiputera.ledger.db.DatabaseUrl;
import io.github.gradiputera.ledger.db.Migrations;
import io.github.gradiputera.ledger.http.HttpApi;
import io.github.gradiputera.ledger.posting.JdbcPostings;
import io.github.gradiputera.ledger.testing.ServiceTokens;
import io.vertx.core.Future;
import io.vertx.core.Vertx;
import io.vertx.core.buffer.Buffer;
import io.vertx.core.http.HttpServer;
import io.vertx.core.json.JsonArray;
import io.vertx.core.json.JsonObject;
import io.vertx.ext.web.client.HttpResponse;
import io.vertx.ext.web.client.WebClient;
import java.net.URI;
import java.net.http.HttpClient;
import java.net.http.HttpRequest;
import java.sql.Connection;
import java.sql.DriverManager;
import java.sql.PreparedStatement;
import java.sql.ResultSet;
import java.sql.SQLException;
import java.sql.Statement;
import java.time.Duration;
import java.util.ArrayList;
import java.util.List;
import java.util.UUID;
import org.junit.jupiter.api.AfterAll;
import org.junit.jupiter.api.BeforeAll;
import org.junit.jupiter.api.Test;

/**
 * Runs against the local Supabase stack. Skipped unless LEDGER_TEST_DATABASE_URL,
 * LEDGER_TEST_SUPABASE_URL and LEDGER_TEST_SUPABASE_KEY are set (the ledger-service CI workflow
 * sets them). Every test uses fresh random user and payment ids and deletes only its own rows.
 */
class LocalStackTest {

  private static DatabaseUrl database;
  private static String supabaseUrl;
  private static String supabaseKey;
  private static Vertx vertx;
  private static WebClient client;
  private static int port;
  private static ServiceTokens tokens;

  @BeforeAll
  static void load() {
    String databaseUrl = System.getenv("LEDGER_TEST_DATABASE_URL");
    supabaseUrl = System.getenv("LEDGER_TEST_SUPABASE_URL");
    supabaseKey = System.getenv("LEDGER_TEST_SUPABASE_KEY");
    assumeTrue(databaseUrl != null && supabaseUrl != null && supabaseKey != null,
        "integration environment not set");
    database = DatabaseUrl.parse(databaseUrl);
    Migrations.migrate(database);

    // The service as Main wires it, with a test key pair standing in for payment-service's.
    vertx = Vertx.vertx();
    tokens = new ServiceTokens();
    TokenVerifier verifier = new TokenVerifier(vertx, JwksLoader.issuerFor(supabaseUrl));
    JwksLoader jwks = new JwksLoader(vertx, supabaseUrl, verifier);
    jwks.start().await();
    assertTrue(verifier.hasKeys(), "JWKS loaded from local Supabase");
    ServiceTokenVerifier serviceTokens = new ServiceTokenVerifier(vertx, tokens.publicKeyPem());
    HttpServer server = vertx.createHttpServer()
        .requestHandler(HttpApi.router(vertx, verifier::verify, jwks::onVerificationFailure,
            serviceTokens::verify, new JdbcPostings(vertx, database)))
        .listen(0)
        .await();
    port = server.actualPort();
    client = WebClient.create(vertx);
  }

  @AfterAll
  static void stop() {
    if (vertx != null) {
      vertx.close().await();
    }
  }

  private static Connection connect() throws SQLException {
    return DriverManager.getConnection(database.jdbcUrl(), database.user(), database.password());
  }

  @Test
  void migrationsCreateTablesInOwnSchemaAndRerunIsNoOp() throws SQLException {
    assertEquals(0, Migrations.migrate(database), "second run applies nothing");
    try (Connection c = connect(); Statement s = c.createStatement()) {
      ResultSet tables = s.executeQuery("""
          select to_regclass('ledger.accounts') is not null,
                 to_regclass('ledger.journal_entries') is not null,
                 to_regclass('ledger.journal_lines') is not null,
                 to_regclass('ledger.flyway_schema_history') is not null,
                 to_regclass('ledger.outbox') is not null""");
      tables.next();
      for (int i = 1; i <= 5; i++) {
        assertTrue(tables.getBoolean(i), "table " + i + " exists in ledger");
      }
      ResultSet history = s.executeQuery(
          "select count(*) from ledger.flyway_schema_history where version in ('1', '2') and success");
      history.next();
      assertEquals(2, history.getInt(1));
      ResultSet accounts = s.executeQuery("select string_agg(code, ',' order by code) from ledger.accounts");
      accounts.next();
      assertEquals("1000,1100,2000,4000,5000", accounts.getString(1));
    }
  }

  /** Inserts one entry with the given (account, debit, credit) lines in one transaction. */
  private static UUID postDirectly(Connection c, long[][] lines, String[] accounts) throws SQLException {
    UUID entry = UUID.randomUUID();
    c.setAutoCommit(false);
    try (PreparedStatement e = c.prepareStatement("""
            insert into journal_entries (id, user_id, idempotency_key, kind, currency)
            values (?, ?, ?, 'opening', 'USD')""");
        PreparedStatement l = c.prepareStatement("""
            insert into journal_lines (entry_id, line_no, account_code, debit_minor, credit_minor)
            values (?, ?, ?, ?, ?)""")) {
      e.setObject(1, entry);
      e.setObject(2, UUID.randomUUID());
      e.setString(3, "it-" + entry);
      e.executeUpdate();
      for (int i = 0; i < lines.length; i++) {
        l.setObject(1, entry);
        l.setInt(2, i + 1);
        l.setString(3, accounts[i]);
        l.setLong(4, lines[i][0]);
        l.setLong(5, lines[i][1]);
        l.executeUpdate();
      }
      c.commit();
      return entry;
    } catch (SQLException ex) {
      c.rollback();
      throw ex;
    } finally {
      c.setAutoCommit(true);
    }
  }

  @Test
  void balancedEntryCommitsAndDebitsEqualCredits() throws SQLException {
    try (Connection c = connect()) {
      UUID entry = postDirectly(c, new long[][] {{10_000, 0}, {0, 10_000}}, new String[] {"1000", "2000"});
      try (PreparedStatement q = c.prepareStatement(
          "select sum(debit_minor), sum(credit_minor) from journal_lines where entry_id = ?")) {
        q.setObject(1, entry);
        ResultSet sums = q.executeQuery();
        sums.next();
        assertEquals(10_000, sums.getLong(1));
        assertEquals(sums.getLong(1), sums.getLong(2), "debits equal credits");
      }
      deleteEntry(c, entry);
    }
  }

  @Test
  void unbalancedOrSingleLineEntryIsRejectedAtCommit() throws SQLException {
    try (Connection c = connect()) {
      SQLException unbalanced = assertThrows(SQLException.class,
          () -> postDirectly(c, new long[][] {{10_000, 0}, {0, 9_999}}, new String[] {"1000", "2000"}));
      assertEquals("23514", unbalanced.getSQLState(), "check_violation");
      SQLException single = assertThrows(SQLException.class,
          () -> postDirectly(c, new long[][] {{10_000, 0}}, new String[] {"1000"}));
      assertEquals("23514", single.getSQLState(), "check_violation");
    }
  }

  @Test
  void journalIsAppendOnly() throws SQLException {
    try (Connection c = connect()) {
      UUID entry = postDirectly(c, new long[][] {{500, 0}, {0, 500}}, new String[] {"5000", "4000"});
      try (PreparedStatement u = c.prepareStatement(
          "update journal_lines set debit_minor = 600 where entry_id = ? and line_no = 1")) {
        u.setObject(1, entry);
        SQLException rejected = assertThrows(SQLException.class, u::executeUpdate);
        assertEquals("23001", rejected.getSQLState(), "restrict_violation");
      }
      deleteEntry(c, entry);
    }
  }

  private static void deleteEntry(Connection c, UUID entry) throws SQLException {
    try (PreparedStatement d = c.prepareStatement("delete from journal_entries where id = ?")) {
      d.setObject(1, entry);
      assertEquals(1, d.executeUpdate());
    }
  }

  @Test
  void roleCannotReachOtherSchemas() throws SQLException {
    try (Connection c = connect(); Statement s = c.createStatement()) {
      for (String schema : new String[] {"account", "payment", "notification", "reporting"}) {
        SQLException denied = assertThrows(SQLException.class,
            () -> s.executeQuery("select 1 from " + schema + ".any_table"));
        assertEquals("42501", denied.getSQLState(), "insufficient_privilege on " + schema);
      }
    }
  }

  @Test
  void supabaseGuestTokenWorksOnReadRoutesButNotOnPostings() throws Exception {
    String guest = guestToken();
    assertEquals(401, client.post(port, "localhost", "/ledger/postings").send().await().statusCode());
    assertEquals(401, client.post(port, "localhost", "/ledger/postings")
        .putHeader("Authorization", "Bearer " + guest)
        .sendJsonObject(posting(UUID.randomUUID(), "success", 1250)).await().statusCode(),
        "user token on postings");
    assertEquals(501, client.get(port, "localhost", "/ledger/journal")
        .putHeader("Authorization", "Bearer " + guest)
        .send().await().statusCode(), "user token on a read route");
  }

  @Test
  void successPostingIsBalancedPublishedAndIdempotent() throws SQLException {
    UUID user = UUID.randomUUID();
    UUID payment = UUID.randomUUID();
    try {
      HttpResponse<Buffer> first = post(user, posting(payment, "success", 1250));
      assertEquals(201, first.statusCode());
      JsonArray entries = first.bodyAsJsonObject().getJsonArray("entries");
      assertEquals(1, entries.size());
      String entryId = entries.getJsonObject(0).getString("id");
      assertEquals(4, entries.getJsonObject(0).getJsonArray("lines").size());

      HttpResponse<Buffer> repeat = post(user, posting(payment, "success", 1250));
      assertEquals(200, repeat.statusCode(), "repeat answers 200");
      assertEquals(entryId, repeat.bodyAsJsonObject().getJsonArray("entries").getJsonObject(0).getString("id"));

      try (Connection c = connect()) {
        assertEquals(1, count(c, "select count(*) from journal_entries where user_id = ?", user));
        long[] sums = sums(c, user, null);
        assertEquals(1250 + 37, sums[0], "debits: settlement and fee");
        assertEquals(sums[0], sums[1], "debits equal credits");
        try (PreparedStatement q = c.prepareStatement(
            "select deliveries, envelope from outbox where envelope -> 'data' ->> 'entry_id' = ?")) {
          q.setString(1, entryId);
          ResultSet row = q.executeQuery();
          assertTrue(row.next(), "outbox row written with the entry");
          assertEquals(1, row.getInt(1), "enqueued for the reporting consumer group");
          JsonObject envelope = new JsonObject(row.getString(2));
          assertEquals("ledger.entry-posted.v1", envelope.getString("type"));
          assertEquals("ledger-service", envelope.getString("source"));
          assertEquals("DC", envelope.getString("site"));
          assertEquals(payment.toString(), envelope.getJsonObject("data").getString("payment_id"));
          assertEquals(4, envelope.getJsonObject("data").getJsonArray("lines").size());
          assertFalse(row.next(), "one event per entry, none for the repeat");
        }
      }
    } finally {
      cleanUp(user, payment);
    }
  }

  @Test
  void timeoutPostingReversesToZero() throws SQLException {
    UUID user = UUID.randomUUID();
    UUID payment = UUID.randomUUID();
    try {
      HttpResponse<Buffer> response = post(user, posting(payment, "timeout", 1000));
      assertEquals(201, response.statusCode());
      JsonArray entries = response.bodyAsJsonObject().getJsonArray("entries");
      assertEquals("payment", entries.getJsonObject(0).getString("kind"));
      assertEquals("reversal", entries.getJsonObject(1).getString("kind"));
      try (Connection c = connect()) {
        assertEquals(2, count(c, "select count(*) from journal_entries where user_id = ?", user));
        assertEquals(1, count(c, """
            select count(*) from journal_entries r join journal_entries p on r.reverses_entry_id = p.id
             where r.user_id = ? and r.kind = 'reversal' and p.kind = 'payment'""", user));
        for (String account : new String[] {"1100", "2000", "4000", "5000"}) {
          long[] sums = sums(c, user, account);
          assertEquals(sums[0], sums[1], "account " + account + " nets to zero");
        }
        assertEquals(2, count(c, """
            select count(*) from outbox
             where deliveries = 1 and envelope -> 'data' ->> 'payment_id' = ?::text""", payment));
      }
    } finally {
      cleanUp(user, payment);
    }
  }

  @Test
  void declinedPostsNothing() throws SQLException {
    UUID user = UUID.randomUUID();
    UUID payment = UUID.randomUUID();
    for (String scenario : new String[] {"declined", "insufficient_funds"}) {
      HttpResponse<Buffer> response = post(user, posting(payment, scenario, 1000));
      assertEquals(200, response.statusCode(), scenario);
      assertEquals(0, response.bodyAsJsonObject().getJsonArray("entries").size(), scenario);
    }
    try (Connection c = connect()) {
      assertEquals(0, count(c, "select count(*) from journal_entries where user_id = ?", user));
    }
  }

  @Test
  void concurrentDuplicatesStoreOneEntry() throws SQLException {
    UUID user = UUID.randomUUID();
    UUID payment = UUID.randomUUID();
    try {
      List<Future<HttpResponse<Buffer>>> calls = new ArrayList<>();
      for (int i = 0; i < 4; i++) {
        calls.add(client.post(port, "localhost", "/ledger/postings")
            .putHeader("Authorization", "Bearer " + tokens.token(user.toString()))
            .sendJsonObject(posting(payment, "success", 500)));
      }
      List<Integer> statuses = new ArrayList<>();
      for (Future<HttpResponse<Buffer>> call : calls) {
        statuses.add(call.await().statusCode());
      }
      statuses.sort(null);
      assertEquals(List.of(200, 200, 200, 201), statuses);
      try (Connection c = connect()) {
        assertEquals(1, count(c, "select count(*) from journal_entries where user_id = ?", user));
      }
    } finally {
      cleanUp(user, payment);
    }
  }

  private static JsonObject posting(UUID payment, String scenario, long amount) {
    return new JsonObject()
        .put("payment_id", payment.toString())
        .put("scenario", scenario)
        .put("amount_minor", amount)
        .put("currency", "USD");
  }

  private static HttpResponse<Buffer> post(UUID user, JsonObject body) {
    return client.post(port, "localhost", "/ledger/postings")
        .putHeader("Authorization", "Bearer " + tokens.token(user.toString()))
        .sendJsonObject(body)
        .await();
  }

  private static int count(Connection c, String sql, Object parameter) throws SQLException {
    try (PreparedStatement q = c.prepareStatement(sql)) {
      q.setObject(1, parameter);
      ResultSet row = q.executeQuery();
      row.next();
      return row.getInt(1);
    }
  }

  /** Debit and credit totals of the user's lines, optionally for one account. */
  private static long[] sums(Connection c, UUID user, String account) throws SQLException {
    try (PreparedStatement q = c.prepareStatement("""
        select coalesce(sum(l.debit_minor), 0), coalesce(sum(l.credit_minor), 0)
          from journal_lines l join journal_entries e on e.id = l.entry_id
         where e.user_id = ? and (?::text is null or l.account_code = ?::text)""")) {
      q.setObject(1, user);
      q.setString(2, account);
      q.setString(3, account);
      ResultSet row = q.executeQuery();
      row.next();
      return new long[] {row.getLong(1), row.getLong(2)};
    }
  }

  /** Deletes only what one test created: its outbox rows, then its entries (lines cascade). */
  private static void cleanUp(UUID user, UUID payment) throws SQLException {
    try (Connection c = connect();
        PreparedStatement outbox = c.prepareStatement(
            "delete from outbox where envelope -> 'data' ->> 'payment_id' = ?::text");
        PreparedStatement entries = c.prepareStatement("delete from journal_entries where user_id = ?")) {
      outbox.setObject(1, payment);
      outbox.executeUpdate();
      entries.setObject(1, user);
      entries.executeUpdate();
    }
  }

  /** Signs in anonymously against local Supabase Auth and returns the access token. */
  private static String guestToken() throws Exception {
    HttpClient http = HttpClient.newBuilder().connectTimeout(Duration.ofSeconds(10)).build();
    HttpRequest request = HttpRequest.newBuilder(URI.create(supabaseUrl + "/auth/v1/signup"))
        .timeout(Duration.ofSeconds(10))
        .header("apikey", supabaseKey)
        .header("Content-Type", "application/json")
        .POST(HttpRequest.BodyPublishers.ofString("{}"))
        .build();
    java.net.http.HttpResponse<String> response =
        http.send(request, java.net.http.HttpResponse.BodyHandlers.ofString());
    assertEquals(200, response.statusCode(), "anonymous sign-in");
    return new JsonObject(response.body()).getString("access_token");
  }
}
