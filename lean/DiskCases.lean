import Ripsaw

open Ripsaw.Disk

def main : IO Unit := do
  let bits := [false, true]
  for automatic in bits do
    for solo in bits do
      for sameLabel in bits do
        if solo && !sameLabel then continue
        -- No evidence, one spike, changed direction, sustained, lost reading, exit.
        for phase in [:6] do
          for issued in bits do
            for guarded in bits do
              for age in [0, 1, 999, 1000, 1001, 1249, 1250, 1999, 2000] do
                if issued && age < 1000 then continue
                let live := phase != 5
                let ready := !(guarded && live)
                let next := if issued then 2000 else 1000
                let s : Input := ⟨ready, automatic, solo, sameLabel, phase == 3 || phase == 5, live, age, next⟩
                IO.println s!"{automatic} {solo} {sameLabel} {phase} {issued} {guarded} {age} {waitIO s} {allow s}"
