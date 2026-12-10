package io.github.gradiputera.ledger.testing;

import io.vertx.core.json.JsonObject;
import java.nio.charset.StandardCharsets;
import java.security.GeneralSecurityException;
import java.security.KeyPair;
import java.security.KeyPairGenerator;
import java.security.Signature;
import java.security.spec.ECGenParameterSpec;
import java.util.Base64;
import java.util.UUID;

/**
 * Test-only issuer of payment-service style tokens: an EC P-256 key pair generated in memory for
 * each instance, and tokens signed by hand so tests can also forge bad headers and claims.
 */
public final class ServiceTokens {

  private static final Base64.Encoder B64 = Base64.getUrlEncoder().withoutPadding();

  private final KeyPair keys;

  public ServiceTokens() {
    try {
      KeyPairGenerator generator = KeyPairGenerator.getInstance("EC");
      generator.initialize(new ECGenParameterSpec("secp256r1"));
      keys = generator.generateKeyPair();
    } catch (GeneralSecurityException e) {
      throw new IllegalStateException(e);
    }
  }

  /** The public key as SPKI PEM, the format of PAYMENT_SERVICE_PUBLIC_KEY. */
  public String publicKeyPem() {
    String body = Base64.getMimeEncoder(64, "\n".getBytes(StandardCharsets.US_ASCII))
        .encodeToString(keys.getPublic().getEncoded());
    return "-----BEGIN PUBLIC KEY-----\n" + body + "\n-----END PUBLIC KEY-----\n";
  }

  /** Claims of a valid token for {@code userId}, issued now with a 60-second lifetime. */
  public static JsonObject claims(String userId) {
    long now = System.currentTimeMillis() / 1000;
    return new JsonObject()
        .put("iss", "payment-service")
        .put("aud", "ledger-service")
        .put("sub", userId)
        .put("act", new JsonObject().put("sub", "payment-service"))
        .put("iat", now)
        .put("exp", now + 60)
        .put("jti", UUID.randomUUID().toString());
  }

  /** A valid token for {@code userId}. */
  public String token(String userId) {
    return sign(claims(userId));
  }

  /** Signs {@code claims} with ES256. */
  public String sign(JsonObject claims) {
    return sign(new JsonObject().put("alg", "ES256").put("typ", "JWT"), claims);
  }

  /** Signs with ES256 whatever the header says, so tests can send a mismatched {@code alg}. */
  public String sign(JsonObject header, JsonObject claims) {
    String input = encode(header) + "." + encode(claims);
    try {
      Signature signature = Signature.getInstance("SHA256withECDSAinP1363Format");
      signature.initSign(keys.getPrivate());
      signature.update(input.getBytes(StandardCharsets.US_ASCII));
      return input + "." + B64.encodeToString(signature.sign());
    } catch (GeneralSecurityException e) {
      throw new IllegalStateException(e);
    }
  }

  /** An unsigned token ({@code alg: none}). */
  public static String unsigned(JsonObject claims) {
    return encode(new JsonObject().put("alg", "none").put("typ", "JWT")) + "." + encode(claims) + ".";
  }

  private static String encode(JsonObject json) {
    return B64.encodeToString(json.encode().getBytes(StandardCharsets.UTF_8));
  }
}
