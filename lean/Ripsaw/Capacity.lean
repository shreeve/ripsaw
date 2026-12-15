import Std

namespace Ripsaw.Capacity

-- One Linux quota gives q microseconds of CPU in a period of p microseconds.
-- Keep partial capacity usable without exceeding an existing whole-token bound.
def budget (slots q p : Nat) : Nat := min slots ((q - 1) / p + 1)

theorem wholeTokens {slots q p : Nat} (hs : 0 < slots) (hq : 0 < q) (hp : 0 < p) :
    0 < budget slots q p ∧ budget slots q p ≤ slots ∧
    (budget slots q p = slots ∨ q ≤ budget slots q p * p) ∧
    ∀ n, n < budget slots q p → n * p < q := by
  unfold budget
  refine ⟨Nat.lt_min.mpr ⟨hs, Nat.succ_pos _⟩, Nat.min_le_left _ _, ?_, ?_⟩
  · by_cases h : slots ≤ (q - 1) / p + 1
    · exact Or.inl (Nat.min_eq_left h)
    · right
      rw [Nat.min_eq_right (by omega)]
      have upper : q - 1 < ((q - 1) / p + 1) * p :=
        (Nat.div_lt_iff_lt_mul hp).mp (Nat.lt_succ_self ((q - 1) / p))
      omega
  · intro n hn
    have lower := (Nat.le_div_iff_mul_le hp).mp (show n ≤ (q - 1) / p by omega)
    omega

-- The order in which we encounter two ancestor quotas cannot change capacity.
theorem orderIndependent (slots q p q' p' : Nat) :
    budget (budget slots q p) q' p' = budget (budget slots q' p') q p := by
  unfold budget
  omega

end Ripsaw.Capacity
