package io.github.gradiputera.ledger.posting;

import java.util.ArrayList;
import java.util.List;

/**
 * The posting rules of ADR 0006, as pure functions:
 *
 * <ul>
 *   <li>success: one {@code payment} entry: debit 1100 Settlement Receivable, credit 2000 Customer
 *       Funds, then the fee lines debit 5000 Processing Expense, credit 4000 Fee Revenue;
 *   <li>timeout: the same {@code payment} entry, then a {@code reversal} entry with every line
 *       mirrored, so the net effect is zero;
 *   <li>declined and insufficient funds: no entry.
 * </ul>
 *
 * <p>The fee is 3 % of the amount, rounded down; fee lines are left out when it is zero.
 */
public final class PostingRules {

  /** One journal line: exactly one of debit and credit is positive. */
  public record Line(String account, long debitMinor, long creditMinor) {
    Line mirrored() {
      return new Line(account, creditMinor, debitMinor);
    }
  }

  /** An entry to store; {@code reversal} entries reverse the first entry of the same plan. */
  public record PlannedEntry(String kind, String idempotencyKey, List<Line> lines) {}

  private PostingRules() {}

  public static long feeMinor(long amountMinor) {
    return amountMinor * 3 / 100;
  }

  /** The idempotency key of a payment's first entry, unique per user. */
  public static String paymentKey(PostingRequest request) {
    return "payment:" + request.paymentId();
  }

  public static List<PlannedEntry> plan(PostingRequest request) {
    return switch (request.scenario()) {
      case "success" -> List.of(paymentEntry(request));
      case "timeout" -> {
        PlannedEntry payment = paymentEntry(request);
        List<Line> mirrored = payment.lines().stream().map(Line::mirrored).toList();
        yield List.of(payment, new PlannedEntry("reversal", "reversal:" + request.paymentId(), mirrored));
      }
      default -> List.of();
    };
  }

  private static PlannedEntry paymentEntry(PostingRequest request) {
    long amount = request.amountMinor();
    long fee = feeMinor(amount);
    List<Line> lines = new ArrayList<>();
    lines.add(new Line("1100", amount, 0));
    lines.add(new Line("2000", 0, amount));
    if (fee > 0) {
      lines.add(new Line("5000", fee, 0));
      lines.add(new Line("4000", 0, fee));
    }
    return new PlannedEntry("payment", paymentKey(request), List.copyOf(lines));
  }
}
