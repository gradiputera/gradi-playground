package io.github.gradiputera.ledger.auth;

import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertFalse;
import static org.junit.jupiter.api.Assertions.assertThrows;

import io.github.gradiputera.ledger.testing.ServiceTokens;
import io.vertx.core.Vertx;
import io.vertx.core.json.JsonObject;
import java.nio.charset.StandardCharsets;
import java.util.Base64;
import java.util.function.Consumer;
import javax.crypto.Mac;
import javax.crypto.spec.SecretKeySpec;
import org.junit.jupiter.api.AfterAll;
import org.junit.jupiter.api.BeforeAll;
import org.junit.jupiter.api.Test;

class ServiceTokenVerifierTest {

  private static final String USER = "6f1c7d0e-0000-4000-8000-000000000001";

  private static Vertx vertx;
  private static ServiceTokens payment;
  private static ServiceTokens otherKey;
  private static ServiceTokenVerifier verifier;

  @BeforeAll
  static void setUp() {
    vertx = Vertx.vertx();
    payment = new ServiceTokens();
    otherKey = new ServiceTokens();
    verifier = new ServiceTokenVerifier(vertx, payment.publicKeyPem());
  }

  @AfterAll
  static void tearDown() {
    vertx.close().await();
  }

  private static boolean accepted(String token) {
    return verifier.verify(token).map(id -> true).otherwise(false).await();
  }

  private static String withClaims(Consumer<JsonObject> change) {
    JsonObject claims = ServiceTokens.claims(USER);
    change.accept(claims);
    return payment.sign(claims);
  }

  @Test
  void acceptsValidServiceToken() {
    Identity id = verifier.verify(payment.token(USER)).await();
    assertEquals(USER, id.userId());
    assertFalse(id.anonymous());
  }

  @Test
  void acceptsPemWithEscapedNewlines() {
    String escaped = payment.publicKeyPem().replace("\n", "\\n");
    ServiceTokenVerifier fromEnv = new ServiceTokenVerifier(vertx, escaped);
    assertEquals(USER, fromEnv.verify(payment.token(USER)).await().userId());
  }

  @Test
  void rejectsSomethingThatIsNotAPublicKeyPem() {
    assertThrows(IllegalArgumentException.class, () -> new ServiceTokenVerifier(vertx, "not a key"));
  }

  @Test
  void rejectsSupabaseStyleUserToken() {
    long now = System.currentTimeMillis() / 1000;
    JsonObject userClaims = new JsonObject()
        .put("iss", "http://127.0.0.1:54321/auth/v1")
        .put("aud", "authenticated")
        .put("sub", USER)
        .put("iat", now)
        .put("exp", now + 3600)
        .put("is_anonymous", true);
    assertFalse(accepted(otherKey.sign(userClaims)), "user token signed by another key");
    assertFalse(accepted(payment.sign(userClaims)), "user claims even with the right key");
  }

  @Test
  void rejectsWrongSigningKey() {
    assertFalse(accepted(otherKey.token(USER)));
  }

  @Test
  void rejectsWrongIssuerOrAudience() {
    assertFalse(accepted(withClaims(c -> c.put("iss", "account-service"))), "iss");
    assertFalse(accepted(withClaims(c -> c.put("aud", "authenticated"))), "aud");
    assertFalse(accepted(withClaims(c -> c.remove("aud"))), "no aud");
  }

  @Test
  void rejectsOtherAlgorithms() {
    JsonObject claims = ServiceTokens.claims(USER);
    assertFalse(accepted(ServiceTokens.unsigned(claims)), "alg none");
    assertFalse(accepted(hs256(claims)), "alg HS256");
    String mislabeled = payment.sign(new JsonObject().put("alg", "RS256").put("typ", "JWT"), claims);
    assertFalse(accepted(mislabeled), "alg RS256 header");
    assertFalse(accepted("not-a-jwt"), "malformed");
  }

  @Test
  void requiresPaymentServiceActor() {
    assertFalse(accepted(withClaims(c -> c.remove("act"))), "no act");
    assertFalse(accepted(withClaims(c -> c.put("act", new JsonObject().put("sub", "account-service")))), "other act");
    assertFalse(accepted(withClaims(c -> c.put("act", "payment-service"))), "act not an object");
  }

  @Test
  void requiresUserIdSubject() {
    assertFalse(accepted(withClaims(c -> c.put("sub", "payment-service"))), "sub not a UUID");
    assertFalse(accepted(withClaims(c -> c.remove("sub"))), "no sub");
  }

  @Test
  void enforcesExpiryIssueTimeAndLifetime() {
    long now = System.currentTimeMillis() / 1000;
    assertFalse(accepted(withClaims(c -> c.put("iat", now - 400).put("exp", now - 100))), "expired");
    assertFalse(accepted(withClaims(c -> c.remove("exp"))), "no exp");
    assertFalse(accepted(withClaims(c -> c.remove("iat"))), "no iat");
    assertFalse(accepted(withClaims(c -> c.put("iat", now).put("exp", now + 301))), "lifetime 301 s");
    assertEquals(USER, verifier.verify(withClaims(c -> c.put("iat", now).put("exp", now + 300))).await().userId(),
        "lifetime 300 s");
  }

  private static String hs256(JsonObject claims) {
    Base64.Encoder b64 = Base64.getUrlEncoder().withoutPadding();
    String input = b64.encodeToString("{\"alg\":\"HS256\",\"typ\":\"JWT\"}".getBytes(StandardCharsets.UTF_8))
        + "." + b64.encodeToString(claims.encode().getBytes(StandardCharsets.UTF_8));
    try {
      Mac mac = Mac.getInstance("HmacSHA256");
      mac.init(new SecretKeySpec("test-only-shared-secret-value-32b".getBytes(StandardCharsets.UTF_8), "HmacSHA256"));
      return input + "." + b64.encodeToString(mac.doFinal(input.getBytes(StandardCharsets.US_ASCII)));
    } catch (Exception e) {
      throw new IllegalStateException(e);
    }
  }
}
