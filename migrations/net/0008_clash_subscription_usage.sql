-- Provider-reported traffic and expiry of each Clash subscription, from the subscription-userinfo
-- response header or the info "nodes" in the feed:
-- {"source","uploadBytes","downloadBytes","totalBytes","remainingBytes","expireAt","updatedAt"}.
-- NULL until a fetch reported it. Owned exclusively by slipgate-net (Go);
-- PostgresNetStore.Init re-applies the same idempotent DDL.

ALTER TABLE net.clash_subscriptions
    ADD COLUMN IF NOT EXISTS usage_info JSONB;
