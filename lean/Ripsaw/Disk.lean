import Std

namespace Ripsaw.Disk

-- One proposed start under the last confirmed reading. All durations
-- are in milliseconds. The host meter decides whether the two samples
-- are comparable and refer to the same live attempt and direction.
structure Input where
  ready : Bool
  automatic : Bool
  solo : Bool
  sameLabel : Bool
  confirmed : Bool
  live : Bool
  age : Nat
  next : Nat

def waitIO (s : Input) : Bool :=
  s.ready && s.automatic && !s.solo && s.sameLabel && s.confirmed && s.live &&
  decide (s.age < 1250) && decide (s.age < s.next)

def allow (s : Input) : Bool := s.ready && !waitIO s

theorem safety (s : Input) (h : allow s = true) : s.ready = true := by
  simp [allow] at h
  exact h.1

theorem preciseReason (s : Input) (h : waitIO s = true) :
    s.ready = true ∧ s.automatic = true ∧ s.solo = false ∧ s.sameLabel = true ∧
    s.confirmed = true ∧ s.live = true ∧ s.age < 1250 ∧ s.age < s.next := by
  simpa [waitIO, and_assoc] using h

theorem soloUnchanged (s : Input) (h : s.solo = true) : allow s = s.ready := by
  simp [allow, waitIO, h]

theorem unrelatedUnchanged (s : Input) (h : s.sameLabel = false) : allow s = s.ready := by
  simp [allow, waitIO, h]

theorem recovery (s : Input) (h : s.live = false ∨ s.confirmed = false ∨
    s.automatic = false ∨ 1250 ≤ s.age ∨ s.next ≤ s.age) : allow s = s.ready := by
  rcases h with h|h|h|h|h
  · simp [allow, waitIO, h]
  · simp [allow, waitIO, h]
  · simp [allow, waitIO, h]
  · simp [allow, waitIO, Nat.not_lt_of_ge h]
  · simp [allow, waitIO, Nat.not_lt_of_ge h]

-- Confirmation and renewal never move an existing trial into the future.
-- Only the actual launch spends a trial for the label.
def renew (old : Option Nat) (now : Nat) : Nat := old.getD (now + 1000)

theorem renewal (trial now : Nat) : renew (some trial) now = trial := rfl
theorem firstTrial (now : Nat) : renew none now = now + 1000 := rfl

end Ripsaw.Disk
