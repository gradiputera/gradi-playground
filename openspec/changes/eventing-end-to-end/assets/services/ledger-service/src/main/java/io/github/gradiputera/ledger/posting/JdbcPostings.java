package io.github.gradiputera.ledger.posting;

import io.github.gradiputera.ledger.db.DatabaseUrl;
import io.github.gradiputera.ledger.posting.PostingResult.StoredEntry;
import io.github.gradiputera.ledger.posting.PostingRules.Line;
import io.github.gradiputera.ledger.posting.PostingRules.PlannedEntry;
import io.vertx.core.Future;
import io.vertx.core.Vertx;
import java.sql.Connection;
import java.sql.DriverManager;
import java.sql.PreparedStatement;
import java.sql.ResultSet;
import java.sql.SQLException;
import java.time.Instant;
import java.util.ArrayList;
import java.util.List;
import java.util.Optional;
import java.util.Properties;
import java.util.UUID;

/**
 * Stores postings with JDBC (ADR 0006). Every call runs on a Vert.x worker thread through {@code
 * executeBlocking}, never on the event loop, with one connection per request: a payment needs one
 * posting, so pooling would add little on a scale-to-zero host.
 *
 * <p>A new posting writes its entries, their lines and one {@code ledger.entry-posted.v1} outbox row
 * per entry in one transaction; the outbox trigger publishes the events in that transaction, and
 * the deferred balance triggers check every entry at commit.
 */
public final class JdbcPostings implements Postings {

  private static final String UNIQUE_VIOLATION = "23505";

  private final Vertx vertx;
  private final DatabaseUrl database;

  public JdbcPostings(Vertx vertx, DatabaseUrl database) {
    this.vertx = vertx;
    this.database = database;
  }

  @Override
  public Future<PostingResult> post(String userId, PostingRequest request, TraceContext trace) {
    List<PlannedEntry> plan = PostingRules.plan(request);
    if (plan.isEmpty()) {
      // Declined and insufficient funds post nothing (ADR 0006).
      return Future.succeededFuture(new PostingResult(false, request.paymentId(), List.of()));
    }
    UUID user = UUID.fromString(userId);
    return vertx.executeBlocking(() -> store(user, request, plan, trace), false);
  }

  private Connection connect() throws SQLException {
    Properties props = new Properties();
    props.setProperty("user", database.user());
    props.setProperty("password", database.password());
    // 10-second connect timeout and 10-second statement timeout for request connections.
    props.setProperty("connectTimeout", "10");
    props.setProperty("options", "-c statement_timeout=10000");
    return DriverManager.getConnection(database.jdbcUrl(), props);
  }

  private PostingResult store(UUID user, PostingRequest request, List<PlannedEntry> plan, TraceContext trace)
      throws SQLException {
    try (Connection c = connect()) {
      Optional<PostingResult> existing = load(c, user, request);
      if (existing.isPresent()) {
        return existing.get();
      }
      c.setAutoCommit(false);
      try {
        List<StoredEntry> stored = insert(c, user, request, plan, trace);
        c.commit();
        return new PostingResult(true, request.paymentId(), stored);
      } catch (SQLException e) {
        c.rollback();
        c.setAutoCommit(true);
        if (UNIQUE_VIOLATION.equals(e.getSQLState())) {
          // A concurrent request with the same payment id committed first.
          Optional<PostingResult> winner = load(c, user, request);
          if (winner.isPresent()) {
            return winner.get();
          }
        }
        throw e;
      }
    }
  }

  private static List<StoredEntry> insert(Connection c, UUID user, PostingRequest request, List<PlannedEntry> plan,
      TraceContext trace) throws SQLException {
    List<StoredEntry> stored = new ArrayList<>();
    UUID firstEntry = null;
    try (PreparedStatement entryInsert = c.prepareStatement("""
            insert into journal_entries
              (id, user_id, idempotency_key, kind, payment_id, reverses_entry_id, currency)
            values (?, ?, ?, ?, ?, ?, ?)""");
        PreparedStatement lineInsert = c.prepareStatement("""
            insert into journal_lines (entry_id, line_no, account_code, debit_minor, credit_minor)
            values (?, ?, ?, ?, ?)""");
        PreparedStatement outboxInsert = c.prepareStatement("""
            insert into outbox (id, event_type, envelope) values (?, ?, ?::jsonb)""")) {
      for (PlannedEntry planned : plan) {
        UUID entryId = UUID.randomUUID();
        boolean reversal = "reversal".equals(planned.kind());
        entryInsert.setObject(1, entryId);
        entryInsert.setObject(2, user);
        entryInsert.setString(3, planned.idempotencyKey());
        entryInsert.setString(4, planned.kind());
        entryInsert.setObject(5, request.paymentId());
        entryInsert.setObject(6, reversal ? firstEntry : null);
        entryInsert.setString(7, request.currency());
        entryInsert.executeUpdate();
        if (firstEntry == null) {
          firstEntry = entryId;
        }

        List<Line> lines = planned.lines();
        for (int i = 0; i < lines.size(); i++) {
          lineInsert.setObject(1, entryId);
          lineInsert.setInt(2, i + 1);
          lineInsert.setString(3, lines.get(i).account());
          lineInsert.setLong(4, lines.get(i).debitMinor());
          lineInsert.setLong(5, lines.get(i).creditMinor());
          lineInsert.addBatch();
        }
        lineInsert.executeBatch();

        StoredEntry entry = new StoredEntry(entryId, planned.kind(), request.currency(), lines);
        UUID eventId = UUID.randomUUID();
        outboxInsert.setObject(1, eventId);
        outboxInsert.setString(2, EntryPostedEvent.TYPE);
        outboxInsert.setString(3,
            EntryPostedEvent.envelope(eventId, entry, request.paymentId(), trace, Instant.now()).encode());
        outboxInsert.executeUpdate();
        stored.add(entry);
      }
    }
    return stored;
  }

  /** The stored entries for this payment (payment entry first), if it was posted before. */
  private static Optional<PostingResult> load(Connection c, UUID user, PostingRequest request) throws SQLException {
    List<StoredEntry> entries = new ArrayList<>();
    try (PreparedStatement q = c.prepareStatement("""
            select id, kind, currency
              from journal_entries
             where user_id = ? and idempotency_key in (?, ?)
             order by case kind when 'payment' then 0 else 1 end""");
        PreparedStatement linesQuery = c.prepareStatement("""
            select account_code, debit_minor, credit_minor
              from journal_lines
             where entry_id = ?
             order by line_no""")) {
      q.setObject(1, user);
      q.setString(2, PostingRules.paymentKey(request));
      q.setString(3, "reversal:" + request.paymentId());
      try (ResultSet rows = q.executeQuery()) {
        while (rows.next()) {
          UUID id = rows.getObject(1, UUID.class);
          List<Line> lines = new ArrayList<>();
          linesQuery.setObject(1, id);
          try (ResultSet lineRows = linesQuery.executeQuery()) {
            while (lineRows.next()) {
              lines.add(new Line(lineRows.getString(1), lineRows.getLong(2), lineRows.getLong(3)));
            }
          }
          entries.add(new StoredEntry(id, rows.getString(2), rows.getString(3).trim(), List.copyOf(lines)));
        }
      }
    }
    return entries.isEmpty()
        ? Optional.empty()
        : Optional.of(new PostingResult(false, request.paymentId(), List.copyOf(entries)));
  }
}
