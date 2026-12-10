package io.github.gradiputera.ledger.http;

import io.github.gradiputera.ledger.auth.Identity;
import io.github.gradiputera.ledger.posting.PostingRequest;
import io.github.gradiputera.ledger.posting.Postings;
import io.github.gradiputera.ledger.posting.TraceContext;
import io.vertx.core.Future;
import io.vertx.core.Handler;
import io.vertx.core.Vertx;
import io.vertx.core.json.DecodeException;
import io.vertx.core.json.JsonObject;
import io.vertx.ext.web.Router;
import io.vertx.ext.web.RoutingContext;
import io.vertx.ext.web.handler.BodyHandler;
import java.util.function.Function;
import java.util.logging.Logger;

/** The ledger-service routes. */
public final class HttpApi {

  /** Routing-context key under which the caller's {@link Identity} is stored. */
  public static final String IDENTITY = "identity";

  private static final Logger LOG = Logger.getLogger(HttpApi.class.getName());

  private HttpApi() {}

  /** Largest accepted request body. */
  static final long BODY_LIMIT_BYTES = 16 * 1024;

  /**
   * Builds the router. {@code verify} turns a Supabase user token into an identity; {@code
   * onRejected} runs after such a token was rejected (used to refresh signing keys). {@code
   * verifyServiceToken} checks the payment-service tokens that {@code POST /ledger/postings}
   * accepts instead (ADR 0015), and {@code postings} stores the entries.
   */
  public static Router router(Vertx vertx, Function<String, Future<Identity>> verify, Runnable onRejected,
      Function<String, Future<Identity>> verifyServiceToken, Postings postings) {
    Router router = Router.router(vertx);
    router.route().handler(HttpApi::logRequest);
    router.get("/health").handler(ctx -> json(ctx, 200, new JsonObject().put("status", "ok")));

    Handler<RoutingContext> authenticate = ctx -> authenticate(ctx, verify, onRejected);
    Handler<RoutingContext> authenticateService = ctx -> authenticate(ctx, verifyServiceToken, () -> { });
    router.post("/ledger/postings")
        .handler(BodyHandler.create(false).setBodyLimit(BODY_LIMIT_BYTES))
        .handler(authenticateService)
        .handler(ctx -> post(ctx, postings));
    // Planned endpoints: authenticated now, implemented by later changes (roadmap step 5).
    router.get("/ledger/journal").handler(authenticate).handler(HttpApi::notImplemented);
    router.get("/ledger/general-ledger").handler(authenticate).handler(HttpApi::notImplemented);
    router.get("/ledger/trial-balance").handler(authenticate).handler(HttpApi::notImplemented);
    router.post("/sandbox/reset").handler(authenticate).handler(HttpApi::notImplemented);

    router.errorHandler(404, ctx -> json(ctx, 404, error("not_found", "No such route.")));
    router.errorHandler(405, ctx -> json(ctx, 405, error("method_not_allowed", "Method not allowed.")));
    return router;
  }

  private static void authenticate(RoutingContext ctx, Function<String, Future<Identity>> verify, Runnable onRejected) {
    String header = ctx.request().getHeader("Authorization");
    String prefix = "bearer ";
    if (header == null || header.length() <= prefix.length()
        || !header.regionMatches(true, 0, prefix, 0, prefix.length())) {
      unauthorized(ctx, "missing bearer token");
      return;
    }
    verify.apply(header.substring(prefix.length()).trim()).onComplete(result -> {
      if (result.succeeded()) {
        ctx.put(IDENTITY, result.result());
        ctx.next();
      } else {
        onRejected.run();
        unauthorized(ctx, "invalid token");
      }
    });
  }

  private static void post(RoutingContext ctx, Postings postings) {
    JsonObject body;
    try {
      body = ctx.body().asJsonObject();
    } catch (DecodeException | ClassCastException e) {
      json(ctx, 400, error("invalid_request", "body must be a JSON object"));
      return;
    }
    PostingRequest request;
    try {
      request = PostingRequest.parse(body);
    } catch (IllegalArgumentException e) {
      json(ctx, 400, error("invalid_request", e.getMessage()));
      return;
    }
    Identity caller = ctx.get(IDENTITY);
    TraceContext trace = TraceContext.from(
        ctx.request().getHeader("traceparent"), ctx.request().getHeader("baggage"));
    postings.post(caller.userId(), request, trace).onComplete(result -> {
      if (result.succeeded()) {
        json(ctx, result.result().created() ? 201 : 200, result.result().toJson());
      } else {
        // The cause's class only: database messages can quote row values such as user ids.
        LOG.warning(() -> "posting failed: " + result.cause().getClass().getSimpleName());
        json(ctx, 500, error("internal_error", "The posting could not be stored."));
      }
    });
  }

  private static void unauthorized(RoutingContext ctx, String message) {
    ctx.response().putHeader("WWW-Authenticate", "Bearer realm=\"ledger-service\"");
    json(ctx, 401, error("unauthorized", message));
  }

  private static void notImplemented(RoutingContext ctx) {
    json(ctx, 501, error("not_implemented", "This endpoint is planned and not implemented yet."));
  }

  private static JsonObject error(String code, String message) {
    return new JsonObject().put("error", code).put("message", message);
  }

  private static void json(RoutingContext ctx, int status, JsonObject body) {
    ctx.response()
        .setStatusCode(status)
        .putHeader("Content-Type", "application/json")
        .end(body.encode());
  }

  /** Logs method, route, status and duration only: no headers, tokens, query strings or user ids. */
  private static void logRequest(RoutingContext ctx) {
    long start = System.nanoTime();
    ctx.addEndHandler(done -> {
      String route = ctx.currentRoute() != null && ctx.currentRoute().getPath() != null
          ? ctx.currentRoute().getPath()
          : "unmatched";
      long durationMs = (System.nanoTime() - start) / 1_000_000;
      int status = ctx.response().getStatusCode();
      LOG.info(() -> "request method=" + ctx.request().method() + " route=" + route
          + " status=" + status + " duration_ms=" + durationMs);
    });
    ctx.next();
  }
}
