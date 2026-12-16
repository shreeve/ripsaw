namespace Ripsaw.Session

/- All fields count CPU time in one unit. The OS adapter has validated
   family membership and process identities. A scan supplies a raw sum and
   the increase in directly observed process time since the previous scan. -/
structure Counter where
  total : Nat
  carried : Nat
  pending : Nat
deriving Repr

def scan (s : Counter) (raw direct : Nat) : Counter :=
  let reported := raw + s.carried
  let total := max reported (s.total + direct)
  let short := total - reported
  let confirmed := min s.pending short
  ⟨total, s.carried + confirmed, short - confirmed⟩

-- The first unconfirmed disappearance is a miss. A scan confirming
-- the previous loss may also see a new departure.
def usable (s t : Counter) : Prop :=
  s.carried < t.carried ∨ t.pending = 0

instance (s t : Counter) : Decidable (usable s t) := by
  unfold usable
  infer_instance

theorem measuredWorkSurvives (s : Counter) (raw direct : Nat) :
    s.total + direct ≤ (scan s raw direct).total := by
  simp only [scan]
  omega

theorem partition (s : Counter) (raw direct : Nat) :
    let t := scan s raw direct
    t.total = raw + t.carried + t.pending ∧
    s.carried ≤ t.carried ∧ t.carried ≤ s.carried + s.pending := by
  simp only [scan]
  omega

-- If the OS reports the child's time after wait, that amount needs
-- no correction. A single low scan cannot make a permanent adjustment.
theorem caughtUp (s : Counter) (raw direct : Nat)
    (enough : s.total + direct ≤ raw + s.carried) :
    scan s raw direct = ⟨raw + s.carried, s.carried, 0⟩ := by
  simp only [scan, Counter.mk.injEq]
  omega

theorem firstDrop (s : Counter) (raw direct : Nat)
    (fresh : s.pending = 0) (short : raw + s.carried < s.total + direct) :
    (scan s raw direct).carried = s.carried ∧ ¬usable s (scan s raw direct) := by
  simp only [scan, usable]
  omega

-- With a stable family sum and no new work the second scan is usable
-- and the counter is fixed. No further miss or second refund is possible.
theorem sleeperRecovers (s : Counter) (raw : Nat) :
    let a := scan s raw 0
    let b := scan a raw 0
    usable a b ∧ b.pending = 0 ∧ b.total = a.total ∧ scan b raw 0 = b := by
  have h := partition s raw 0
  generalize scan s raw 0 = a at *
  have e : scan a raw 0 = ⟨a.total, a.carried + a.pending, 0⟩ := by
    simp only [scan, Counter.mk.injEq]
    omega
  dsimp only
  rw [e]
  refine ⟨Or.inr rfl, rfl, rfl, ?_⟩
  simp only [scan, Counter.mk.injEq]
  omega

end Ripsaw.Session
