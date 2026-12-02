-- Per-node account capacity, hiding, exit-IP country and AI platform availability for Clash exits.
-- Owned exclusively by slipgate-net (Go); PostgresNetStore.Init re-applies the same idempotent DDL.

ALTER TABLE net.clash_nodes
    -- 0 = follow the pool default (SLIPGATE_MAX_ACCOUNTS_PER_EXIT_IP), -1 = unlimited,
    -- N > 0 = at most N primary accounts on this node's exit IP. Shadow followers never count.
    ADD COLUMN IF NOT EXISTS max_accounts INTEGER NOT NULL DEFAULT 0,
    -- Hidden nodes keep serving the accounts already bound to them, but leave the default node
    -- lists, the exit pickers and automatic exit assignment (new bindings are refused).
    ADD COLUMN IF NOT EXISTS hidden BOOLEAN NOT NULL DEFAULT FALSE,
    -- ISO 3166-1 alpha-2 country of the exit as reported through the node itself (Cloudflare
    -- trace loc=), the exit IP it was resolved for, and when it was last looked up.
    ADD COLUMN IF NOT EXISTS exit_country TEXT NOT NULL DEFAULT '',
    ADD COLUMN IF NOT EXISTS exit_country_ip TEXT NOT NULL DEFAULT '',
    ADD COLUMN IF NOT EXISTS exit_country_at TIMESTAMPTZ,
    -- Latest availability per AI platform seen through the node's own exit:
    -- [{"platform","status","reason","httpStatus","checkedAt"}].
    ADD COLUMN IF NOT EXISTS platform_checks JSONB NOT NULL DEFAULT '[]'::jsonb;

DO $$
BEGIN
    IF NOT EXISTS (
        SELECT 1 FROM pg_constraint
        WHERE conname = 'clash_nodes_max_accounts_check' AND conrelid = 'net.clash_nodes'::regclass
    ) THEN
        ALTER TABLE net.clash_nodes
            ADD CONSTRAINT clash_nodes_max_accounts_check CHECK (max_accounts >= -1);
    END IF;
END $$;
