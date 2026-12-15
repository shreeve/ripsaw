import Ripsaw.Accounting

namespace Ripsaw.Counterexamples

open Ripsaw.Accounting

-- A cutoff applied to the whole bill would bring 0.009 CPUs of previously
-- ignored activity back into the charge just by launching another task.
def oldBill (w : Window) : Nat :=
  let raw := w.pending * 1_000_000 + w.measured
  if raw < 10_000 then 0 else raw

example : oldBill ⟨0, 9_000⟩ = 0 ∧ oldBill ⟨1, 9_000⟩ = 1_009_000 := by decide
example : bill ⟨0, 9_000⟩ = 0 ∧ bill ⟨1, 9_000⟩ = 1_000_000 := by decide

-- Independent one-task jobs can keep sleeping indefinitely. Assume valid
-- readings, a fixed live limit, no memory pressure and no solo requests.
structure State where
  live : Nat
  previous : Window
  latest : Window

def resting (n : Nat) : State := ⟨n, ⟨0, 0⟩, ⟨0, 0⟩⟩

def mayStart (budget cap : Nat) (s : State) : Prop :=
  s.live < cap ∧ 1_000_000 ≤ free budget s.previous s.latest

def start (s : State) : State :=
  ⟨s.live + 1, launch s.previous, launch s.latest⟩

def quiet (s : State) : State := ⟨s.live, s.latest, ⟨0, 0⟩⟩

inductive Reach (budget cap : Nat) : State → Prop
  | empty : Reach budget cap (resting 0)
  | dispatch {s} : Reach budget cap s → mayStart budget cap s → Reach budget cap (start s)
  | read {s} : Reach budget cap s → Reach budget cap (quiet s)

-- Construct a trace from empty. No assumption that a full pool is reachable.
theorem fillWithSleepers {budget cap n : Nat} (hb : 0 < budget) (hn : n ≤ cap) :
    Reach budget cap (resting n) := by
  induction n with
  | zero => exact .empty
  | succ n ih =>
    have prior := ih (by omega)
    have room : mayStart budget cap (resting n) := by
      simp [mayStart, free, bill, resting]
      omega
    exact .read (.read (.dispatch prior room))

-- A full live limit can hold the next job while every CPU is available.
-- Further quiet samples leave the pool in exactly the same state.
theorem blockedAtAnyCap {budget : Nat} (hb : 0 < budget) (cap : Nat) :
    ∃ s, Reach budget cap s ∧
      free budget s.previous s.latest = 1_000_000 * (budget : Int) ∧
      ¬mayStart budget cap s ∧ quiet s = s := by
  refine ⟨resting cap, fillWithSleepers hb (Nat.le_refl cap), ?_, ?_, rfl⟩
  · simp [free, bill, resting]
  · simp [mayStart, resting]

end Ripsaw.Counterexamples
