# Ripsaw's admission model

A small Lean 4 project checks the rules that decide whether the pool may start another task. Building and running Ripsaw requires only the Go toolchain and the native meter for your platform.

From the repository root, with Elan and Go installed, run

```sh
(cd lean && lake build && lake env leanchecker)
go test -tags=lean -count=1 -v ./lean
go test -tags=lean -count=1 -v -run '^TestSessionAgainstLean$' ./internal/meter
```

Lake uses the version in [lean-toolchain](lean-toolchain). All proofs use the standard library. The Go test runs only when the `lean` build tag is present.

## What is proved

| Model | Guarantee | Assumptions |
| --- | --- | --- |
| [Session](Ripsaw/Session.lean) | Directly observed CPU survives a disappearing worker. A first drop makes no permanent correction. A transfer that catches up is counted once. With a stable sum and no new CPU, the second scan yields a usable, fixed total. | The meter supplies valid family sums and direct increments within Go’s duration range. These checks begin after process identity and exit checks. |
| [Capacity](Ripsaw/Capacity.lean) | A positive quota keeps at least one launch token. The budget stays within the existing ceiling and is the smallest whole count covering the quota when that ceiling allows it. Applying ancestor limits in either order gives the same budget. | The starting bound, quota and period are positive integers. The OS reports every relevant limit. |
| [Accounting](Ripsaw/Accounting.lean) | Each new launch debits exactly one token across two windows. A permitted launch alone cannot cause debt. Removing an attempt cannot reduce the free balance. A fully idle exit has no second refund. | Nonnegative CPU rates already rounded to millionths of a CPU. Each window has its own provisional count. |
| [Recovery](Ripsaw/Recovery.lean) | Two fitting readings open the CPU gate. No rule using only observed history can admit earlier while always respecting the latest bill and rejecting every isolated single-reading opening. | A fixed budget and fully measured, unchanged set of tasks. Work may immediately return to its previous rate. Other admission checks are separate. |
| [Counterexamples](Ripsaw/Counterexamples.lean) | For every fixed live limit there is a reachable state with every token free and a new job blocked indefinitely. The file also shows how filtering the entire bill could make a launch cost 1.009 tokens. | Independent tasks can sleep indefinitely. Readings are valid and no other gate blocks a launch. |
| [Memory](Ripsaw/Memory.lean) | Critical pressure or high stalls prevent growth. Missing readings preserve a previous guard. A warning permits ordinary starts. Only normal pressure permits extra slots. | An eligible task has a token and satisfies the other policy checks. The meter has already classified the OS signal. |
| [Memory need](Ripsaw/MemoryNeed.lean) | An admitted start leaves the margin free beyond every reservation, its own need included, so growth within declared needs fits. An empty pool, a missing reading or an undeclared need never holds. More free memory, an exit or growth within a need cannot hold the first held job. No other job with a need starts while it waits. | A task that outgrows its need raises its job's need and is outside this guarantee. Readings are current. Other gates are separate. Jobs without a need held behind a first held job too large for the tasks with a need to make room for are outside the model. |
| [Solo](Ripsaw/Solo.lean) | During one solo request, live attempts can belong to the owner or to other jobs. They cannot overlap. No launch can occur while other tasks drain. | The owner stays in place until its last task exits. A cancellation request alone leaves running tasks live. |
| [Handoff](Ripsaw/Handoff.lean) | A later solo cannot start with ordinary turns or live attempts remaining. Each start or withdrawal from the snapshot reduces the number owed by one. Later submissions cannot add turns. | The snapshot contains one entry per waiting ordinary job. Other rules may delay a launch and running tasks must exit. |
| [Disk](Ripsaw/Disk.lean) | Disk waits require an otherwise eligible launch, repeated evidence and a live matching label. Solo and unrelated launches retain their eligibility. Recovery or expiry clears a disk hold. Renewing evidence preserves an existing trial deadline. | The meter classifies samples, identities and direction. The event loop supplies elapsed time and discharges trials. |
| [Label](Ripsaw/Label.lean) | A permitted start fits every outstanding positive label limit. Reducing occupancy and removing requests cannot close an open label gate. An empty label always has room for one start. | The input lists describe the same label and include each request until it drains, and a standing `set --label` limit until it is removed. Other gates are independent. |

The counterexamples inform the implementation. A provisional launch is charged separately from filtered CPU readings. The automatic live limit leaves some additional room for a different job behind confirmed sleepers. A hard ceiling still bounds the number of processes the pool starts.

## What the recovery result means

Imagine one CPU and a busy command. Its next reading is zero. At that instant a command about to wake up and one that will sleep for a minute look the same. A rule that starts a second command immediately will sometimes start during a one-reading dip. If we require the rule to avoid **every** such dip, it must wait for one more fitting reading. Ripsaw opens the CPU gate on that second reading.

This is a conditional result. It leaves open whether rejecting every such dip is worth the delay, how often to measure, and what happens when work resumes after two quiet readings. It gives no wall-clock bound and makes no throughput claim.

## Does the Go code agree?

[SessionCases.lean](SessionCases.lean) exercises 1,080 combinations of prior
time, previous corrections, pending loss, directly measured time and the family
sum. [The comparison](../internal/meter/session_lean_test.go) checks the total,
correction, remaining deficit and whether to publish the sample.

[HandoffCases.lean](HandoffCases.lean) generates 1,820 handoffs with up to 12 waiting jobs, cancellations, intervening starts and live counts. [The comparison](handoff_test.go) checks outstanding turns, admission and the next Go dispatch after a late arrival.

[LabelCases.lean](LabelCases.lean) generates 750 combinations of three requests and six live counts. [The Go comparison](label_test.go) checks the effective limit, the hold and the CPU balance before and after cancelling the middle request. It then tries a dispatch.

[CapacityCases.lean](CapacityCases.lean) generates 350 cases for [the Go quota calculation](../internal/cgroup/capacity.go). These include fractional capacity and values just above and below whole CPUs at several quota periods.

[Cases.lean](Cases.lean) computes expected balances from the same definitions used by the proofs. [compare_test.go](compare_test.go) feeds cumulative CPU times into [Pool.Sample](../internal/pool/pool.go), requests a real dispatch, checks the resulting balance and finishes the attempts. For each hold after rates A and B, it keeps the same command queued and feeds A, B, B. This tests both an immediate rebound and a sustained change. The cases include both sides of the 0.01 CPU cutoff, exact token boundaries and bursts above budget. Separate [policy tests](../internal/pool/solo_test.go) and [live tests](../cmd/ripsaw/solo_test.go) exercise solo ownership, including retries and cancellation.

[MemoryCases.lean](MemoryCases.lean) generates every sequence of three normalized readings. [The comparison](memory_test.go) creates independent sleeping tasks at each occupancy of three configurations, then checks both the retained guard and the next start. It covers automatic and explicit ceilings. [Process tests](../cmd/ripsaw/pressure_test.go) verify that recovery starts queued work without a status query or an exit.

[MemoryNeedCases.lean](MemoryNeedCases.lean) generates 7,280 combinations of up to two live tasks, each need and use from 0 to 2 GiB, a candidate need, a waiting first held job and free memory, with and without a reading. [The comparison](memory_need_test.go) checks the reservation, the hold reason and the dispatch, then confirms that a start keeps the reservation and margin within the reading. It sizes the first held job to fit once the running tasks with a need exit, the case where jobs without a need keep starting, and skips the cases where no such job exists. A larger first held job, which also holds jobs without a need until it fits or the pool empties, is covered by the pool's own tests.

[DiskCases.lean](DiskCases.lean) generates 1,080 combinations of evidence, label, trial, age, solo access, exit and independent safety guards. [The comparison](disk_test.go) checks the reported disk reason and actual admission against the Go pool.

The proofs hold for the abstract rules. The comparison checks a finite set of Go executions. Neither establishes meter accuracy, fairness under all arrival patterns, crash recovery or a throughput guarantee.
