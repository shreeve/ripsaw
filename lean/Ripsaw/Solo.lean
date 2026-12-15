import Std

namespace Ripsaw.Solo

-- From the time the oldest request takes ownership until its last exit,
-- count live attempts belonging to the owner and those belonging to others.
structure Live where
  owner : Nat
  others : Nat

-- Mirrors the two solo checks in Pool.JobBlocked. The candidate must be
-- the owner and the total live count must equal the owner's live count.
def allowed (s : Live) (isOwner : Bool) : Prop :=
  isOwner = true ∧ s.owner + s.others = s.owner

def add (s : Live) (isOwner : Bool) : Live :=
  if isOwner then ⟨s.owner + 1, s.others⟩ else ⟨s.owner, s.others + 1⟩

-- The CPU, memory, and job gates can reject more starts. Ignoring those
-- restrictions makes this safety claim cover all of their possible choices.
inductive During : Live → Prop
  | request (n : Nat) : During ⟨0, n⟩
  | dispatch {s isOwner} : During s → allowed s isOwner → During (add s isOwner)
  | exit {s t : Live} : During s → t.owner ≤ s.owner → t.others ≤ s.others → During t

theorem noOverlap {s : Live} (trace : During s) : s.owner = 0 ∨ s.others = 0 := by
  induction trace with
  | request => exact .inl rfl
  | dispatch _ ok _ =>
    obtain ⟨rfl, drained⟩ := ok
    right
    simp [add]
    omega
  | exit _ _ _ ih => omega

theorem noStartWhileDraining {s : Live} (busy : 0 < s.others) (candidate : Bool) :
    ¬allowed s candidate := by
  unfold allowed
  omega

end Ripsaw.Solo
