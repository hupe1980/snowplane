+++
title = "Capacity planning"
description = "Estimate reconciliation demand and choose concurrency, refresh intervals and sharding based on observed load."
weight = 200
[extra]
group = "Operate"
+++

Size the operator from measured reconciliation latency and Snowflake request volume. Counts alone miss the difference between a simple observation and a resource that issues several SHOW and DESCRIBE queries.

## Estimate steady-state work

Divide the active resource count by the refresh interval in seconds for a first estimate. With 3,000 resources and a five-minute interval, expect roughly 10 scheduled reconciliations per second. Processing time and queue delays affect the observed cadence.

| Source of work | How to estimate it |
| --- | --- |
| Managed resources | Multiply the reconciliation rate by the measured number of SQL statements per reconciliation. Include preflight, observation, writes and verification. |
| Events and retries | Add work triggered by spec changes, dependency updates and queue retries. A single observed operation may retry several statements internally. Count each attempt once when using query history. |
| Provider verification | Each healthy provider normally pings on the configured refresh interval. For 100 providers refreshed every 300 seconds, budget about 20 scheduled pings per minute, plus checks on provider events, credential changes and retries. |
| Pod probes | With a ten-second readiness interval, four pods receive roughly 24 scheduled readiness requests per minute. Startup, liveness and readiness add zero provider scans, Snowflake pings or SQL statements. An enabled admission webhook adds a local listener check. |

Compare operation counters with Snowflake query history. A controller operation can issue multiple statements. A conditional check can also finish without any SQL.

## What the limits control

Each manager process has its own token buckets. A managed reconciliation reaching provider resolution takes a token per enabled limit before using the Snowflake client. The Helm defaults are `rateLimit.qps: 10` with burst 20 for each controller and ProviderConfig pair, and `rateLimit.accountQps: 50` with burst 100 shared across controllers for that **namespace and ProviderConfig name**.

Two ProviderConfigs pointing at one Snowflake account have separate budgets. Four active shards with traffic for the same provider can admit up to 200 managed reconciliations per second in aggregate at the default sustained provider limit, assuming sufficient concurrency and controller diversity. Bursts can temporarily exceed that rate. Queries within a reconciliation, internal retries and ProviderConfig connectivity checks receive no separate token. Establish an account-wide SQL budget from measured demand across all managers and providers.

Watch `snowplane_rate_limit_waits_total` and `snowplane_account_rate_limit_waits_total` alongside queue depth.

| Signal | First adjustment to evaluate |
| --- | --- |
| Growing queue, spare account capacity | Increase `controller.maxConcurrentReconciles` gradually. The limit applies per controller. |
| Rate-limit waits or high query latency | Reduce concurrency, review expensive observations or lengthen `controller.requeueInterval`. |
| High memory use | Measure watched object count and size. Narrow namespace and Secret watches where safe. |
| Slow recovery after restarts | Measure initial list time, cache synchronization and the burst of observations separately. |

## Scale without duplicate writers

Additional replicas support failover under leader election. For active parallel work, [configure sharding](@/production-guide.md#horizontal-scaling). All shards need compatible watches and access to their dependencies. Each manager retains a cache, so total memory may rise even when work is evenly divided.

Measure with representative object mixes. Record percentile latency, queue depth, retries, rate-limit waits, memory and Snowflake operation counts before and after each change. Test both a quiet interval and a parent update with many children. See [observability](@/observability.md).
