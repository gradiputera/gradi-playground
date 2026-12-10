package io.github.gradiputera.ledger.posting;

import java.security.SecureRandom;
import java.util.HexFormat;
import java.util.regex.Matcher;
import java.util.regex.Pattern;

/**
 * The W3C trace context and logical site (ADR 0012) an event carries. A valid incoming {@code
 * traceparent} keeps its trace id and flags with a new span id; otherwise a new trace starts. The
 * site is {@code DRC} only when the {@code baggage} header has the member {@code site=DRC}.
 */
public record TraceContext(String traceparent, String site) {

  private static final Pattern TRACEPARENT =
      Pattern.compile("^00-([0-9a-f]{32})-([0-9a-f]{16})-([0-9a-f]{2})$");
  private static final String ZERO_TRACE = "0".repeat(32);
  private static final SecureRandom RANDOM = new SecureRandom();

  public static TraceContext from(String traceparentHeader, String baggageHeader) {
    String traceparent;
    Matcher m = traceparentHeader == null ? null : TRACEPARENT.matcher(traceparentHeader.trim());
    if (m != null && m.matches() && !ZERO_TRACE.equals(m.group(1))) {
      traceparent = "00-" + m.group(1) + "-" + randomHex(8) + "-" + m.group(3);
    } else {
      traceparent = "00-" + randomHex(16) + "-" + randomHex(8) + "-01";
    }
    return new TraceContext(traceparent, siteFrom(baggageHeader));
  }

  static String siteFrom(String baggage) {
    if (baggage == null) {
      return "DC";
    }
    for (String member : baggage.split(",")) {
      String keyValue = member.split(";", 2)[0];
      int eq = keyValue.indexOf('=');
      if (eq > 0 && "site".equals(keyValue.substring(0, eq).trim())
          && "DRC".equals(keyValue.substring(eq + 1).trim())) {
        return "DRC";
      }
    }
    return "DC";
  }

  private static String randomHex(int bytes) {
    byte[] b = new byte[bytes];
    do {
      RANDOM.nextBytes(b);
    } while (isZero(b));
    return HexFormat.of().formatHex(b);
  }

  private static boolean isZero(byte[] b) {
    for (byte x : b) {
      if (x != 0) {
        return false;
      }
    }
    return true;
  }
}
