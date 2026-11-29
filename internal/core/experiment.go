package core

import (
	"crypto/md5"
	"math"
	"math/big"
	"strings"
)

// ControlKey is the name Flagsmith gives the control group of an experiment.
const ControlKey = "control"

// Arm is one group of an experiment: control or a variant.
type Arm struct {
	Key    string  `json:"key"`
	Value  string  `json:"value"`
	Weight float64 `json:"weight"` // percent of enrolled identities
}

// Allocation is how Flagsmith splits identities for one running experiment:
// first a percentage split decides who is enrolled, then a second hash picks
// the variant. It is read from the environment document, the same data a
// server-side SDK uses for local evaluation.
type Allocation struct {
	ExperimentID int     `json:"experiment_id"`
	Flag         string  `json:"flag"`
	Env          string  `json:"env"`
	Rollout      float64 `json:"rollout_percent"` // share of identities enrolled, 0..100
	SegmentKey   string  `json:"-"`               // hash seed of the enrolment split
	Seed         string  `json:"-"`               // hash seed of the variant split
	HashPrefix   string  `json:"-"`               // identity key = HashPrefix + identifier
	Control      Arm     `json:"control"`
	Variants     []Arm   `json:"variants"`
}

// Arms returns control first, then the variants.
func (a Allocation) Arms() []Arm {
	return append([]Arm{a.Control}, a.Variants...)
}

// Assign returns whether an identifier is enrolled and which arm it gets.
// Identities that are not enrolled are served the control value but are not
// part of the experiment.
func (a Allocation) Assign(identifier string) (bool, Arm) {
	key := a.HashPrefix + identifier
	if HashPercent(a.SegmentKey, key) > a.Rollout {
		return false, a.Control
	}
	p := HashPercent(a.Seed, key)
	start := 0.0
	for _, v := range a.Variants {
		if p >= start && p < start+v.Weight {
			return true, v
		}
		start += v.Weight
	}
	return true, a.Control
}

var mod9999 = big.NewInt(9999)

// HashPercent is Flagsmith's bucketing hash (flag_engine.utils.hashing): md5 of
// the ids joined by commas, as a number in [0, 100).
func HashPercent(ids ...string) float64 {
	for it := 1; ; it++ {
		parts := make([]string, 0, len(ids)*it)
		for i := 0; i < it; i++ {
			parts = append(parts, ids...)
		}
		sum := md5.Sum([]byte(strings.Join(parts, ",")))
		n := new(big.Int).SetBytes(sum[:])
		v := float64(new(big.Int).Mod(n, mod9999).Int64()) / 9998 * 100
		if v != 100 {
			return v
		}
	}
}

// ArmStats counts one arm of an experiment for a yes/no metric.
type ArmStats struct {
	N    int `json:"identities"`
	Conv int `json:"conversions"`
}

// Rate is the conversion rate, 0..1.
func (s ArmStats) Rate() float64 {
	if s.N == 0 {
		return 0
	}
	return float64(s.Conv) / float64(s.N)
}

// ChanceToWin compares a variant with control the way Flagsmith does
// (experimentation/stats.py: delta-method normal approximation of the
// relative lift). ok is false when there is not enough data.
func ChanceToWin(control, variant ArmStats) (lift, chance float64, ok bool) {
	if control.N < 2 || variant.N < 2 || control.Conv == 0 {
		return 0, 0, false
	}
	cm, vm := control.Rate(), variant.Rate()
	cv := varianceOf(control)
	vv := varianceOf(variant)
	lift = (vm - cm) / cm
	v := vv/(float64(variant.N)*cm*cm) + vm*vm*cv/(float64(control.N)*math.Pow(cm, 4))
	se := math.Sqrt(v)
	if se == 0 {
		switch {
		case lift > 0:
			return lift, 1, true
		case lift < 0:
			return lift, 0, true
		}
		return lift, 0.5, true
	}
	return lift, 0.5 * math.Erfc(-(lift/se)/math.Sqrt2), true
}

// varianceOf is the sample variance of 0/1 values (sum == sum of squares).
func varianceOf(s ArmStats) float64 {
	n, sum := float64(s.N), float64(s.Conv)
	return math.Max(0, (sum-sum*sum/n)/(n-1))
}

// Event is one experimentation event in Flagsmith's SDK event format.
type Event struct {
	Event       string `json:"event"`
	FeatureName string `json:"feature_name,omitempty"`
	Identifier  string `json:"identifier"`
	Timestamp   int64  `json:"timestamp"` // milliseconds
	Value       any    `json:"value,omitempty"`
}

// ExposureEvent is the event name Flagsmith uses for "this identity saw a variant".
const ExposureEvent = "$flag_exposure"
