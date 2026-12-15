import Std

namespace Ripsaw.Accounting

/- Pool.Free rounds each measured rate to millionths of a CPU before
   summing. Assume the rates have already been rounded. Each window has
   its own pending count because a first reading can reconcile a launch
   in the latest window while its previous charge remains provisional. -/
structure Window where
  pending : Nat
  measured : Nat

def bill (w : Window) : Nat :=
  w.pending * 1_000_000 + (if w.measured < 10_000 then 0 else w.measured)

def launch (w : Window) : Window := { w with pending := w.pending + 1 }

def free (budget : Nat) (a b : Window) : Int :=
  1_000_000 * (budget : Int) - (max (bill a) (bill b) : Nat)

theorem launchCost (w : Window) : bill (launch w) = bill w + 1_000_000 := by
  by_cases h : w.measured < 10_000 <;> simp [bill, launch, h, Nat.add_mul] <;> omega

theorem exactDebit (budget : Nat) (a b : Window) :
    free budget (launch a) (launch b) = free budget a b - 1_000_000 := by
  unfold free
  rw [launchCost, launchCost]
  omega

theorem admittedLaunchNeverCreatesDebt {budget : Nat} {a b : Window}
    (ok : 1_000_000 ≤ free budget a b) :
    0 ≤ free budget (launch a) (launch b) := by
  rw [exactDebit]
  omega

theorem loweringBudget (budget reduction : Nat) (a b : Window)
    (h : reduction ≤ budget) :
    free (budget - reduction) a b = free budget a b - 1_000_000 * (reduction : Int) := by
  unfold free
  omega

-- A departed task is removed from both windows, with its own charge in
-- each. Removing a zero-cost record cannot create a new token.
def depart (w x : Window) : Window :=
  ⟨w.pending - x.pending, w.measured - x.measured⟩

theorem billAfterExit (w x : Window) : bill (depart w x) ≤ bill w := by
  by_cases a : w.measured < 10_000 <;> by_cases b : w.measured - x.measured < 10_000 <;>
    simp [bill, depart, a, b] <;> omega

theorem exitCannotDecreaseFree (budget : Nat) (a b x y : Window) :
    free budget a b ≤ free budget (depart a x) (depart b y) := by
  have old := billAfterExit a x
  have new := billAfterExit b y
  unfold free
  omega

theorem idleExitNoDoubleRefund (budget : Nat) (a b : Window) :
    free budget (depart a ⟨0, 0⟩) (depart b ⟨0, 0⟩) = free budget a b := by
  simp [depart]

-- With no new launches and complete measurements of all live tasks,
-- two quiet aggregate readings suffice to release the entire budget.
theorem twoQuiet (budget a b : Nat) (ha : a < 10_000) (hb : b < 10_000) :
    free budget ⟨0, a⟩ ⟨0, b⟩ = 1_000_000 * (budget : Int) := by
  simp [free, bill, ha, hb]

-- One large reading closes admission no matter what the other window says.
theorem burstClosesAdmission (budget : Nat) (a b : Window)
    (h : budget * 1_000_000 ≤ bill b) : free budget a b ≤ 0 := by
  unfold free
  omega

end Ripsaw.Accounting
