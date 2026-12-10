package io.github.gradiputera.ledger.auth;

import io.vertx.core.Future;
import io.vertx.core.Vertx;
import io.vertx.core.json.JsonObject;
import io.vertx.ext.auth.JWTOptions;
import io.vertx.ext.auth.PubSecKeyOptions;
import io.vertx.ext.auth.authentication.TokenCredentials;
import io.vertx.ext.auth.jwt.JWTAuth;
import io.vertx.ext.auth.jwt.JWTAuthOptions;
import java.nio.charset.StandardCharsets;
import java.util.Base64;
import java.util.List;
import java.util.regex.Pattern;

/**
 * Validates the short-lived service tokens payment-service issues for {@code POST
 * /ledger/postings} (ADR 0015). Supabase Free has no authorization server for machine clients, so
 * the caller signs the token itself with its own EC P-256 key:
 *
 * <ul>
 *   <li>algorithm ES256 only, signed with the key whose SPKI PEM is configured here;
 *   <li>{@code iss} {@value #ISSUER}, {@code aud} containing {@value #AUDIENCE};
 *   <li>{@code iat} and {@code exp} required, {@code exp} in the future (30-second leeway), and a
 *       lifetime ({@code exp - iat}) of at most {@value #MAX_LIFETIME_SECONDS} seconds;
 *   <li>{@code sub} is the end user's id (a UUID), and {@code act.sub} is {@value #ISSUER} (RFC
 *       8693 actor claim).
 * </ul>
 *
 * <p>Supabase user tokens are signed with other keys and carry another issuer, so they fail here.
 */
public final class ServiceTokenVerifier {

  public static final String ISSUER = "payment-service";
  public static final String AUDIENCE = "ledger-service";
  static final long MAX_LIFETIME_SECONDS = 300;

  private static final Pattern UUID_PATTERN =
      Pattern.compile("^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$");

  private final JWTAuth auth;

  /**
   * Creates a verifier for the given SPKI PEM public key ({@code -----BEGIN PUBLIC KEY-----}).
   * Literal {@code \n} sequences, as some environment variable editors store them, are accepted in
   * place of newlines.
   */
  public ServiceTokenVerifier(Vertx vertx, String publicKeyPem) {
    String pem = normalizePem(publicKeyPem);
    if (!pem.contains("-----BEGIN PUBLIC KEY-----") || !pem.contains("-----END PUBLIC KEY-----")) {
      throw new IllegalArgumentException("PAYMENT_SERVICE_PUBLIC_KEY must be an SPKI PEM public key");
    }
    this.auth = JWTAuth.create(vertx, new JWTAuthOptions()
        .addPubSecKey(new PubSecKeyOptions().setAlgorithm("ES256").setBuffer(pem))
        .setJWTOptions(new JWTOptions()
            .setIssuer(ISSUER)
            .setAudience(List.of(AUDIENCE))
            .setLeeway(30)));
  }

  /** Replaces literal {@code \n} sequences with newlines and trims the value. */
  public static String normalizePem(String value) {
    if (value == null) {
      return "";
    }
    return value.replace("\\n", "\n").trim();
  }

  /** Verifies a service token; the identity is the end user the payment is made for. */
  public Future<Identity> verify(String token) {
    String alg;
    try {
      alg = headerAlgorithm(token);
    } catch (RuntimeException e) {
      return Future.failedFuture("malformed token");
    }
    if (!"ES256".equals(alg)) {
      return Future.failedFuture("algorithm not allowed");
    }
    return auth.authenticate(new TokenCredentials(token)).compose(user -> {
      JsonObject claims = user.attributes().getJsonObject("accessToken", new JsonObject());
      if (!(claims.getValue("exp") instanceof Number exp)) {
        return Future.failedFuture("token has no expiry");
      }
      if (!(claims.getValue("iat") instanceof Number iat)) {
        return Future.failedFuture("token has no issue time");
      }
      if (exp.longValue() - iat.longValue() > MAX_LIFETIME_SECONDS) {
        return Future.failedFuture("token lifetime too long");
      }
      if (!(claims.getValue("sub") instanceof String subject) || !UUID_PATTERN.matcher(subject).matches()) {
        return Future.failedFuture("token subject is not a user id");
      }
      if (!(claims.getValue("act") instanceof JsonObject act) || !ISSUER.equals(act.getValue("sub"))) {
        return Future.failedFuture("token has no payment-service actor");
      }
      return Future.succeededFuture(new Identity(subject, false));
    });
  }

  private static String headerAlgorithm(String token) {
    int dot = token.indexOf('.');
    if (dot <= 0) {
      throw new IllegalArgumentException("no header");
    }
    byte[] header = Base64.getUrlDecoder().decode(token.substring(0, dot));
    return new JsonObject(new String(header, StandardCharsets.UTF_8)).getString("alg");
  }
}
