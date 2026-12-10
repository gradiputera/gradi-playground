package io.github.gradiputera.ledger.posting;

import io.vertx.core.json.JsonObject;
import java.math.BigDecimal;
import java.util.Set;
import java.util.UUID;
import java.util.regex.Pattern;

/** A validated {@code POST /ledger/postings} body. */
public record PostingRequest(UUID paymentId, String scenario, long amountMinor, String currency) {

  public static final Set<String> SCENARIOS = Set.of("success", "declined", "timeout", "insufficient_funds");
  static final long MAX_AMOUNT_MINOR = 100_000_000L;

  private static final Set<String> FIELDS = Set.of("payment_id", "scenario", "amount_minor", "currency");
  private static final Pattern UUID_PATTERN =
      Pattern.compile("^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$");
  private static final Pattern CURRENCY = Pattern.compile("^[A-Z]{3}$");

  /** Parses and validates a request body; throws {@link IllegalArgumentException} with a reason. */
  public static PostingRequest parse(JsonObject body) {
    if (body == null) {
      throw new IllegalArgumentException("body must be a JSON object");
    }
    for (String field : body.fieldNames()) {
      if (!FIELDS.contains(field)) {
        throw new IllegalArgumentException("unknown field: " + field);
      }
    }
    if (!(body.getValue("payment_id") instanceof String paymentId) || !UUID_PATTERN.matcher(paymentId).matches()) {
      throw new IllegalArgumentException("payment_id must be a UUID");
    }
    if (!(body.getValue("scenario") instanceof String scenario) || !SCENARIOS.contains(scenario)) {
      throw new IllegalArgumentException("scenario must be one of success, declined, timeout, insufficient_funds");
    }
    long amount = integer(body.getValue("amount_minor"));
    if (amount < 1 || amount > MAX_AMOUNT_MINOR) {
      throw new IllegalArgumentException("amount_minor must be between 1 and " + MAX_AMOUNT_MINOR);
    }
    if (!(body.getValue("currency") instanceof String currency) || !CURRENCY.matcher(currency).matches()) {
      throw new IllegalArgumentException("currency must be an ISO 4217 code such as USD");
    }
    return new PostingRequest(UUID.fromString(paymentId), scenario, amount, currency);
  }

  /** Accepts only whole JSON numbers; 1.5, "10" or true are rejected. */
  private static long integer(Object value) {
    if (value instanceof Integer || value instanceof Long || value instanceof Short || value instanceof Byte) {
      return ((Number) value).longValue();
    }
    if (value instanceof Number number) {
      try {
        return new BigDecimal(number.toString()).longValueExact();
      } catch (ArithmeticException | NumberFormatException e) {
        throw new IllegalArgumentException("amount_minor must be an integer");
      }
    }
    throw new IllegalArgumentException("amount_minor must be an integer");
  }
}
