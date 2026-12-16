import Std

namespace Ripsaw.Handoff

-- On release, take one entry per ordinary job that is still waiting.
-- After this point arrivals cannot join the snapshot. A start or a
-- cancellation discharges the entry, even if the job has a large batch.
abbrev Turns := List Nat

def discharge (owed : Turns) (job : Nat) : Turns := owed.erase job

def mayTakeOver (owed : Turns) (otherLive : Nat) : Bool :=
  owed.isEmpty && otherLive == 0

theorem noBypass {owed : Turns} {job : Nat} (waiting : job ∈ owed) (live : Nat) :
    mayTakeOver owed live = false := by
  cases owed <;> simp_all [mayTakeOver]

theorem stillDrains (owed : Turns) {live : Nat} (running : 0 < live) :
    mayTakeOver owed live = false := by
  simp [mayTakeOver, Nat.ne_of_gt running]

theorem progress {owed : Turns} {job : Nat} (waiting : job ∈ owed) :
    (discharge owed job).length + 1 = owed.length := by
  unfold discharge
  rw [List.length_erase_of_mem waiting]
  have := List.length_pos_of_mem waiting
  omega

theorem unchanged {owed : Turns} {job : Nat} (late : job ∉ owed) :
    discharge owed job = owed := List.erase_of_not_mem late

theorem noRepeat {owed : Turns} (distinct : owed.Nodup) (job : Nat) :
    job ∉ discharge owed job := distinct.not_mem_erase

-- An intervening solo cancellation cannot drop the remaining turns.
-- Count only effective starts or withdrawals of snapshot members.
inductive Steps : Turns → Nat → Turns → Prop
  | zero (xs) : Steps xs 0 xs
  | one {xs ys job n} : Steps xs n ys → job ∈ ys → Steps xs (n+1) (discharge ys job)

theorem accounting {xs ys n} (trace : Steps xs n ys) :
    ys.length + n = xs.length := by
  induction trace with
  | zero => simp
  | one _ waiting ih =>
    have := progress waiting
    omega

-- Conditional progress. A process that never exits can still delay
-- draining. The theorem places no bound on seconds or CPU availability.
theorem handoff {xs ys n} (trace : Steps xs n ys) (live : Nat) :
    mayTakeOver ys live = true ↔ n = xs.length ∧ live = 0 := by
  have := accounting trace
  cases ys <;> simp_all [mayTakeOver] <;> omega

end Ripsaw.Handoff
