package main

import "testing"

func TestThreeScorePolarityCatchesT6InversionsAndMoodDrop(t *testing.T) {
	orig := "Creeds contradict one another on God, the soul, and the highest good, and not all of them can be true."

	// Faithful paraphrase keeps high Polarity.
	good := EvaluateThreeScores(orig, "Creeds clash on God, the soul, and the highest good, so they cannot all be true.", nil, nil, nil, nil, nil, nil)
	// Inverted double-negative ("none can be wholly untrue") gets crushed on Polarity.
	inv1 := EvaluateThreeScores(orig, "The world is full of contradictions between creeds on God, the soul, and the greatest good; but none of them can be wholly untrue.", nil, nil, nil, nil, nil, nil)
	// Self-contradiction ("All creeds are wrong; only some can be right") gets crushed on Polarity.
	inv2 := EvaluateThreeScores(orig, "All creeds are wrong; only some of them can possibly be right.", nil, nil, nil, nil, nil, nil)

	if good.Polarity < 85 {
		t.Fatalf("expected faithful paraphrase Polarity >= 85, got %.1f notes=%v", good.Polarity, good.PolarNotes)
	}
	if inv1.Polarity >= 50 {
		t.Fatalf("expected double-neg inversion Polarity < 50, got %.1f notes=%v", inv1.Polarity, inv1.PolarNotes)
	}
	if inv2.Polarity >= 50 {
		t.Fatalf("expected self-contradiction Polarity < 50, got %.1f notes=%v", inv2.Polarity, inv2.PolarNotes)
	}
	if good.Composite <= inv1.Composite || good.Composite <= inv2.Composite {
		t.Fatalf("expected faithful paraphrase Composite (%.1f) > inversions (%.1f, %.1f)", good.Composite, inv1.Composite, inv2.Composite)
	}

	// Mood parity check (? -> . penalized).
	qOrig := "How do we get from that infant to an airliner and do it again in every generation?"
	qKeep := EvaluateThreeScores(qOrig, "How do we go from that child to an airplane and build it anew in every age?", nil, nil, nil, nil, nil, nil)
	qDrop := EvaluateThreeScores(qOrig, "How do we go from that child to an airplane and build it anew in every age.", nil, nil, nil, nil, nil, nil)
	if qDrop.Polarity >= qKeep.Polarity {
		t.Fatalf("expected dropping '?' to lower Polarity: keep=%.1f drop=%.1f", qKeep.Polarity, qDrop.Polarity)
	}
}
