package io.github.gradiputera.ledger.posting;

import io.vertx.core.Future;

/** Stores the journal entries for a payment outcome. */
@FunctionalInterface
public interface Postings {

  /** Posts {@code request} for {@code userId}; repeated requests return the stored entries. */
  Future<PostingResult> post(String userId, PostingRequest request, TraceContext trace);
}
