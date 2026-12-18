import Std

namespace Ripsaw.MemoryNeed

-- A live task: its job's need (zero when undeclared) and its latest
-- measured use, in any fixed unit.
structure Task where
  need : Nat
  use : Nat
deriving DecidableEq

-- What live tasks may still grow into.
def reserved : List Task → Nat
  | [] => 0
  | t :: ts => (t.need - t.use) + reserved ts

-- The memory gate for a waiting job with this need. `free` is the latest
-- reading, if any. `behind` says a different job is the first held for
-- memory and still waits. Other gates are separate.
def holds (margin : Nat) (free : Option Nat) (live : List Task) (need : Nat)
    (behind : Bool) : Bool :=
  match free with
  | none => false
  | some f => decide (need ≠ 0 ∧ live ≠ [] ∧
      (behind = true ∨ f < reserved live + need + margin))

theorem reservedAppend (a b : List Task) :
    reserved (a ++ b) = reserved a + reserved b := by
  induction a with
  | nil => simp [reserved]
  | cons t ts ih => simp [reserved, ih]; omega

-- Later uses of the same tasks, and how much each grew.
def growth : List Task → List Nat → Nat
  | t :: ts, u :: us => (u - t.use) + growth ts us
  | _, _ => 0

-- Every task stays within its need.
def within : List Task → List Nat → Prop
  | t :: ts, u :: us => u ≤ t.need ∧ within ts us
  | [], [] => True
  | _, _ => False

theorem growthFits : ∀ (live : List Task) (later : List Nat),
    within live later → growth live later ≤ reserved live
  | [], [] , _ => by simp [growth, reserved]
  | [], _ :: _, h => by simp [within] at h
  | _ :: _, [], h => by simp [within] at h
  | t :: ts, u :: us, h => by
    have := growthFits ts us h.2
    simp only [growth, reserved]
    have := h.1
    omega

-- A start sets aside the new task's whole need, since it has used
-- nothing yet. After an admission the reservation and margin fit.
theorem admitFits {margin f need : Nat} {live : List Task}
    (declared : need ≠ 0) (busy : live ≠ [])
    (admit : holds margin (some f) live need false = false) :
    reserved (⟨need, 0⟩ :: live) + margin ≤ f := by
  simp [holds, declared, busy] at admit
  simp [reserved]
  omega

-- If every task, the new one included, stays within its need, all their
-- future growth fits in the memory free at admission, less the margin.
theorem safety {margin f need : Nat} {live : List Task} {later : List Nat}
    (declared : need ≠ 0) (busy : live ≠ [])
    (admit : holds margin (some f) live need false = false)
    (stay : within (⟨need, 0⟩ :: live) later) :
    growth (⟨need, 0⟩ :: live) later + margin ≤ f := by
  have := growthFits _ _ stay
  have := admitFits declared busy admit
  omega

-- Work makes progress, and the gate fails open.
theorem emptyStarts (margin : Nat) (free : Option Nat) (need : Nat) (behind : Bool) :
    holds margin free [] need behind = false := by
  cases free <;> simp [holds]

theorem noReading (margin : Nat) (live : List Task) (need : Nat) (behind : Bool) :
    holds margin none live need behind = false := rfl

theorem undeclared (margin : Nat) (free : Option Nat) (live : List Task) (behind : Bool) :
    holds margin free live 0 behind = false := by
  cases free <;> simp [holds]

-- An exit, or growth within the need, never raises the reservation.
theorem exitReleases (a b : List Task) (t : Task) :
    reserved (a ++ b) ≤ reserved (a ++ t :: b) := by
  simp [reservedAppend, reserved]

theorem growReleases (a b : List Task) {need use later : Nat} (grow : use ≤ later) :
    reserved (a ++ ⟨need, later⟩ :: b) ≤ reserved (a ++ ⟨need, use⟩ :: b) := by
  simp [reservedAppend, reserved]
  omega

-- More free memory or a smaller reservation never holds the first held
-- job after it was admitted. A busy pool cannot become empty and refill.
theorem monotone {margin f f' need : Nat} {before after : List Task}
    (drain : before = [] → after = [])
    (smaller : reserved after ≤ reserved before) (more : f ≤ f')
    (admit : holds margin (some f) before need false = false) :
    holds margin (some f') after need false = false := by
  by_cases e : after = []
  · subst e; exact emptyStarts _ _ _ _
  · have busy : before ≠ [] := fun h => e (drain h)
    simp [holds, busy] at admit
    simp [holds, e]
    omega

-- While a different job is first held and waits, no job with a need
-- starts in a busy pool with a reading.
theorem waitsBehind {margin f need : Nat} {live : List Task}
    (declared : need ≠ 0) (busy : live ≠ []) :
    holds margin (some f) live need true = true := by
  simp [holds, declared, busy]

theorem admittedIsFirst {margin f need : Nat} {live : List Task} {behind : Bool}
    (declared : need ≠ 0) (busy : live ≠ [])
    (admit : holds margin (some f) live need behind = false) : behind = false := by
  cases behind
  · rfl
  · rw [waitsBehind declared busy] at admit; contradiction

end Ripsaw.MemoryNeed
