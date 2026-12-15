# Ripsaw's admission model

A small Lean 4 project checks the rules that decide whether the pool may start another task. Building and running Ripsaw requires only the Go toolchain and the native meter for your platform.

From the repository root, with Elan and Go installed, run

```sh
(cd lean && lake build && lake env leanchecker)
go test -tags=lean -count=1 -v ./lean
```

Lake uses the version in [lean-toolchain](lean-toolchain). All proofs use the standard library. The Go test runs only when the `lean` build tag is present.

## What is proved

| Model | Guarantee | Assumptions |
| --- | --- | --- |
| [Capacity](Ripsaw/Capacity.lean) | A positive quota keeps at least one launch token. The budget stays within the existing ceiling and is the smallest whole count covering the quota when that ceiling allows it. Applying ancestor limits in either order gives the same budget. | The starting bound, quota and period are positive integers. The OS reports every relevant limit. |
| [Accounting](Ripsaw/Accounting.lean) | Each new launch debits exactly one token across two windows. A permitted launch alone cannot cause debt. Removing an attempt cannot reduce the free balance. A fully idle exit has no second refund. | Nonnegative CPU rates already rounded to millionths of a CPU. Each window has its own provisional count. |
| [Counterexamples](Ripsaw/Counterexamples.lean) | For every fixed live limit there is a reachable state with every token free and a new job blocked indefinitely. The file also shows how filtering the entire bill could make a launch cost 1.009 tokens. | Independent tasks can sleep indefinitely. Readings are valid and no other gate blocks a launch. |
| [Memory](Ripsaw/Memory.lean) | Critical pressure or high stalls prevent growth. Missing readings preserve a previous guard. A warning permits ordinary starts. Only normal pressure permits extra slots. | An eligible task has a token and satisfies the other policy checks. The meter has already classified the OS signal. |
| [Solo](Ripsaw/Solo.lean) | During one solo request, live attempts can belong to the owner or to other jobs. They cannot overlap. No launch can occur while other tasks drain. | The owner stays in place until its last task exits. A cancellation request alone leaves running tasks live. |

The counterexamples inform the implementation. A provisional launch is charged separately from filtered CPU readings. The automatic live limit leaves some additional room for a different job behind confirmed sleepers. A hard ceiling still bounds the number of processes the pool starts.

## Does the Go code agree?

[CapacityCases.lean](CapacityCases.lean) generates 350 cases for [the Go quota calculation](../internal/cgroup/capacity.go). These include fractional capacity and values just above and below whole CPUs at several quota periods.

[Cases.lean](Cases.lean) computes expected balances from the same definitions used by the proofs. [compare_test.go](compare_test.go) feeds cumulative CPU times into [Pool.Sample](../internal/pool/pool.go), requests a real dispatch, checks the resulting balance and finishes the attempts. The cases include both sides of the 0.01 CPU cutoff, exact token boundaries and bursts above budget. Separate [policy tests](../internal/pool/solo_test.go) and [live tests](../cmd/ripsaw/solo_test.go) exercise solo ownership, including retries and cancellation.

[MemoryCases.lean](MemoryCases.lean) generates every sequence of three normalized readings. [The comparison](memory_test.go) creates independent sleeping tasks at each occupancy of three configurations, then checks both the retained guard and the next start. It covers automatic and explicit ceilings. [Process tests](../cmd/ripsaw/pressure_test.go) verify that recovery starts queued work without a status query or an exit.

The proofs hold for the abstract rules. The comparison checks a finite set of Go executions. Neither establishes meter accuracy, fairness under all arrival patterns, crash recovery or a throughput guarantee.
