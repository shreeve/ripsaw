import Std

namespace Ripsaw.Memory

-- Inputs are normalized by the platform meter. Critical is the macOS
-- signal. High is the Linux PSI threshold. Unknown can follow either.
inductive Level where
  | normal | warning | critical | high | unknown
deriving DecidableEq, Repr

structure State where
  latest : Level
  guarded : Bool

def observe (s : State) (level : Level) : State :=
  match level with
  | .critical | .high => ⟨level, true⟩
  | .normal | .warning => ⟨level, false⟩
  | .unknown => ⟨level, s.guarded⟩

-- Assume a full token is available, the candidate is otherwise eligible
-- and any extra slot is supported by fresh measurements of other sleepers.
def allows (s : State) (live regular cap : Nat) : Bool :=
  decide (live < cap) && (live == 0 || !s.guarded) &&
    (decide (live < regular) || decide (s.latest = .normal))

theorem emptyCanStart (s : State) {regular cap : Nat}
    (hr : 0 < regular) (hc : 0 < cap) : allows s 0 regular cap = true := by
  simp [allows, hr, hc]

theorem pressureBlocksGrowth (s : State) {level : Level} {live : Nat}
    (urgent : level = .critical ∨ level = .high) (running : 0 < live)
    (regular cap : Nat) : allows (observe s level) live regular cap = false := by
  rcases urgent with rfl | rfl <;> simp [allows, observe, Nat.ne_of_gt running]

-- Any mixture of high and missing readings keeps the guard until a
-- confirmed lower reading. This includes arbitrarily long sensor outages.
theorem guardPersists (xs : List Level) (s : State) (active : s.guarded = true)
    (noRelief : ∀ l ∈ xs, l ≠ .normal ∧ l ≠ .warning) :
    (xs.foldl observe s).guarded = true := by
  induction xs generalizing s with
  | nil => exact active
  | cons head tail ih =>
    have h := noRelief head (by simp)
    apply ih (observe s head)
    · cases head <;> simp_all [observe]
    · exact fun l hl => noRelief l (List.mem_cons_of_mem _ hl)

-- Ordinary work needs no task exit or intervening normal sample to recover.
theorem warningRestoresOrdinary (s : State) {live regular cap : Nat}
    (room : live < regular) (bound : regular ≤ cap) :
    allows (observe s .warning) live regular cap = true := by
  have hc := Nat.lt_of_lt_of_le room bound
  simp [allows, observe, room, hc]

theorem extraRequiresNormal {s : State} {live regular cap : Nat}
    (extra : regular ≤ live) (permitted : allows s live regular cap = true) :
    s.latest = .normal := by
  simp [allows, Nat.not_lt_of_ge extra] at permitted
  exact permitted.2

theorem normalRestoresCapacity (s : State) {live cap : Nat}
    (room : live < cap) (regular : Nat) :
    allows (observe s .normal) live regular cap = true := by
  simp [allows, observe, room]

end Ripsaw.Memory
