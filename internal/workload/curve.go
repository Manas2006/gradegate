package workload

import (
	"math"
	"math/rand"
	"sort"
	"time"
)

// Submission is one grading run.
type Submission struct {
	Student int
	Attempt int           // 1 for the first submission, 2+ for resubmits
	At      time.Duration // offset from the start of the window
}

// DeadlineCurve generates submissions over a window that ends at the
// deadline. First submissions follow an exponential "procrastination" curve:
// the arrival rate grows toward the deadline, with a fraction `tailShare` of
// students submitting in the final tenth of the window. Each submission is
// followed by resubmits with probability resubmitP (students fix a failing
// test and try again a few minutes later), capped at maxAttempts.
//
// The shape is a model, not data: swap in real Gradescope submission
// timestamps when they are available.
type DeadlineCurve struct {
	Students    int
	Window      time.Duration
	TailShare   float64 // share of first submissions in the last 10% of the window (default 0.5)
	ResubmitP   float64 // chance of another attempt after each one (0 = no resubmits)
	MaxAttempts int     // default 3
	Seed        int64
}

// Generate returns submissions sorted by time.
func (c DeadlineCurve) Generate() []Submission {
	if c.TailShare <= 0 || c.TailShare >= 1 {
		c.TailShare = 0.5
	}
	if c.ResubmitP < 0 || c.ResubmitP >= 1 {
		c.ResubmitP = 0
	}
	if c.MaxAttempts <= 0 {
		c.MaxAttempts = 3
	}
	rng := rand.New(rand.NewSource(c.Seed))
	// Time-to-deadline is exponential with rate k: P(T < 0.1W) = tailShare.
	k := -math.Log(1-c.TailShare) / 0.1
	W := float64(c.Window)
	var out []Submission
	for s := 0; s < c.Students; s++ {
		var toDeadline float64
		for {
			toDeadline = rng.ExpFloat64() / k
			if toDeadline <= 1 {
				break
			}
		}
		at := W * (1 - toDeadline)
		out = append(out, Submission{Student: s, Attempt: 1, At: time.Duration(at)})
		for a := 2; a <= c.MaxAttempts && rng.Float64() < c.ResubmitP; a++ {
			at += W * (0.005 + 0.02*rng.Float64()) // a few "minutes" later
			if at > W {
				break // missed the deadline; late submissions are out of scope
			}
			out = append(out, Submission{Student: s, Attempt: a, At: time.Duration(at)})
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].At < out[j].At })
	return out
}
