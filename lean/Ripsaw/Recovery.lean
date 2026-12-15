import Ripsaw.Accounting

namespace Ripsaw.Recovery

open Ripsaw.Accounting

/- Consider one waiting launch, a fixed budget and a fixed set of fully
   measured tasks. Each reading is their aggregate CPU rate in millionths.
   A rule may use the whole past, but cannot inspect the next reading. -/
abbrev Rule := List Nat → Nat → Nat → Prop

def fits (budget rate : Nat) : Prop :=
  bill ⟨0, rate⟩ + 1_000_000 ≤ budget * 1_000_000

def twoReadings (budget : Nat) : Rule := fun _ previous latest =>
  1_000_000 ≤ free budget ⟨0, previous⟩ ⟨0, latest⟩

def respectsBudget (budget : Nat) (rule : Rule) : Prop :=
  ∀ past previous latest, rule past previous latest → fits budget latest

-- If work briefly subsides, then returns on the next observation, the
-- rule must not have launched during that isolated opening.
def rejectsSingleDip (budget : Nat) (rule : Rule) : Prop :=
  ∀ past previous latest next,
    ¬fits budget previous → fits budget latest → ¬fits budget next →
    ¬rule past previous latest

theorem opensExactly (budget : Nat) (past : List Nat) (previous latest : Nat) :
    twoReadings budget past previous latest ↔
      fits budget previous ∧ fits budget latest := by
  unfold twoReadings fits free
  omega

theorem twoReadingsMeetsBoth (budget : Nat) :
    respectsBudget budget (twoReadings budget) ∧
    rejectsSingleDip budget (twoReadings budget) := by
  constructor
  · intro past previous latest yes
    exact ((opensExactly budget past previous latest).mp yes).2
  · intro past previous latest _ blocked _ _ yes
    exact blocked ((opensExactly budget past previous latest).mp yes).1

-- A return to the previous rate is always a possible continuation of
-- this history. Any rule admitting earlier would violate one of the two
-- requirements on that continuation, regardless of how far it looks back.
theorem mostPermissive {budget : Nat} {rule : Rule}
    (safe : respectsBudget budget rule) (stable : rejectsSingleDip budget rule)
    {past : List Nat} {previous latest : Nat} (yes : rule past previous latest) :
    twoReadings budget past previous latest := by
  have room := safe past previous latest yes
  apply (opensExactly budget past previous latest).mpr
  refine ⟨?_, room⟩
  exact Classical.byContradiction fun blocked =>
    stable past previous latest previous blocked room blocked yes

-- One busy CPU, a quiet reading, and then the same CPU becomes busy again.
example : ¬rejectsSingleDip 1 (fun _ _ latest => fits 1 latest) := by
  intro stable
  have busy : ¬fits 1 1_000_000 := by unfold fits; decide
  have quiet : fits 1 0 := by unfold fits; decide
  exact stable [] 1_000_000 0 1_000_000 busy quiet busy quiet

end Ripsaw.Recovery
