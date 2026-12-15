# Working on Ripsaw

To run a workload, follow [RUNNERS.md](RUNNERS.md).

Before changing scheduling, resource measurement or wait reporting, read
[LESSONS.md](LESSONS.md) for past failures and [DESIGN.md](DESIGN.md) for the current rules.

Keep `ripsaw run -- command` useful without workload predictions. A live command can cost
zero CPUs or many. Keep CPU accounting separate from process limits, fairness and memory safety.

For a new reason to delay work, show what triggers the wait, how to see it and what releases it.
Test both the hold and recovery with work queued. For a bug, reproduce the failure first and
keep the regression test. Record the evidence behind any change to these rules.
