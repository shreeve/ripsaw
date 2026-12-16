import Std

namespace Ripsaw.Label

-- One exact label, with one entry for every outstanding submission.
-- A zero entry means that the submitter imposes no limit.
def combine (x y : Nat) : Nat :=
  if x = 0 then y else if y = 0 then x else min x y

def ceiling (requests : List Nat) : Nat := requests.foldr combine 0

def permits (bound live : Nat) : Bool :=
  decide (bound = 0 ∨ live < bound)

theorem combinePermits (x y live : Nat) :
    permits (combine x y) live = true ↔
      permits x live = true ∧ permits y live = true := by
  by_cases hx : x = 0 <;> by_cases hy : y = 0 <;>
    simp [combine, permits, hx, hy] <;> omega

-- A permitted launch respects every outstanding positive limit, even
-- if multiple callers disagree. Other admission gates may still hold it.
theorem launchIff (requests : List Nat) (live : Nat) :
    permits (ceiling requests) live = true ↔
      ∀ n ∈ requests, n = 0 ∨ live + 1 ≤ n := by
  induction requests with
  | nil => simp [ceiling, permits]
  | cons x xs ih =>
    change permits (combine x (ceiling xs)) live = true ↔ _
    rw [combinePermits, ih]
    simp [permits, Nat.lt_iff_add_one_le]

-- Finishing or cancelling a submission cannot close an open gate.
-- The live count may also fall, as it does on a task exit.
theorem release {before after : List Nat} {oldLive newLive : Nat}
    (fewer : after ⊆ before) (drain : newLive ≤ oldLive)
    (openBefore : permits (ceiling before) oldLive = true) :
    permits (ceiling after) newLive = true := by
  rw [launchIff] at openBefore ⊢
  intro n h
  have := openBefore n (fewer h)
  omega

-- A stricter limit can arrive while many tasks are already running.
-- Even then this gate cannot block the first task of an empty label.
theorem emptyCanStart (requests : List Nat) :
    permits (ceiling requests) 0 = true := by
  rw [launchIff]
  intro n _
  omega

end Ripsaw.Label
