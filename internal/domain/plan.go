package domain

import (
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"
)

// The layer-3 budget (DESIGN §5.1) is one envelope per work item, spent
// by every stage — interactive or autonomous — until it runs dry and a
// human gate offers a top-up. There are no per-stage allocations: review
// and verify need no protected share because the workflow cannot land a
// feature without them, so an empty envelope defers them behind a top-up
// rather than skipping them.

// Remaining returns the credits left in the envelope given the work
// item's credit-equivalent spend so far, clamped at 0 (an unbudgeted
// envelope has nothing to remain).
func (b Budget) Remaining(spent float64) float64 {
	if b.Envelope <= 0 {
		return 0
	}
	return math.Max(0, float64(b.Envelope)-spent)
}

// ByokCreditsPer1KTokens converts a BYOK session's tokens into a credit-
// equivalent so one credit-denominated plan governs both hosted and BYOK
// spend (DESIGN §5.1). A single default rate; per-provider rates are a
// later refinement. 0.5 credits/1K ≈ $0.005/1K, a mid local rate.
const ByokCreditsPer1KTokens = 0.5

// CreditsToDollars converts AI credits to USD: 1 credit = $0.01, the
// Copilot usage-based rate in effect since 2026-06-01.
const CreditsToDollars = 0.01

// FormatDollars renders a credit figure as adaptive-precision USD. Whole
// totals read as "$4.20"; a sub-cent figure that would collapse to "$0.00"
// gains decimal places, and one below a tenth of a cent falls back to a
// credit count so a stage's real cost never reads as free.
func FormatDollars(credits float64) string {
	d := credits * CreditsToDollars
	switch {
	case d <= 0:
		return "$0.00"
	case d >= 0.01:
		return fmt.Sprintf("$%.2f", d)
	case d >= 0.001:
		return fmt.Sprintf("$%.3f", d)
	default:
		return fmt.Sprintf("%.2g credits", credits)
	}
}

// ParseDollars reads a budget a person typed — "5", "5.50", "$5",
// "1,200" — as US dollars and returns it in credits, the unit every
// envelope is stored in. A credit is a cent, so a figure finer than a cent
// is refused rather than rounded: whatever was typed is what is stored.
// Negative figures are refused; "0" is 0, which callers read as uncapped.
func ParseDollars(s string) (int, error) {
	t := strings.TrimSpace(s)
	t = strings.TrimSpace(strings.TrimPrefix(t, "$"))
	t = strings.ReplaceAll(t, ",", "")
	if t == "" {
		return 0, errors.New("a dollar amount, like 5 or 12.50")
	}
	v, err := strconv.ParseFloat(t, 64)
	if err != nil || math.IsNaN(v) || math.IsInf(v, 0) {
		return 0, fmt.Errorf("%q is not a dollar amount, like 5 or 12.50", s)
	}
	if v < 0 {
		return 0, fmt.Errorf("%q is negative; a budget is $0 (uncapped) or more", s)
	}
	cents := math.Round(v / CreditsToDollars)
	if math.Abs(cents*CreditsToDollars-v) > 1e-9 {
		return 0, fmt.Errorf("%q is finer than a cent", s)
	}
	if cents > math.MaxInt32 {
		return 0, fmt.Errorf("%q is too large a budget", s)
	}
	return int(cents), nil
}

// DollarsInput renders a credit figure the way an input field holds it,
// for ParseDollars to read back: 500 → "5", 550 → "5.5".
func DollarsInput(credits int) string {
	return strconv.FormatFloat(float64(credits)*CreditsToDollars, 'f', -1, 64)
}

// CreditEquivalent returns the raw usage aggregate as a credit figure at the
// default rate. Booked rows return Credits directly; legacy raw rows use the
// token fallback. See CreditEquivalentAt for a per-provider rate.
func (s Spend) CreditEquivalent() float64 { return s.CreditEquivalentAt(0) }

// CreditEquivalentAt converts a raw usage aggregate at ratePer1K credits per
// 1000 tokens. Booked rows return Credits directly, including an authoritative
// zero. Legacy raw rows use the token fallback. A non-positive rate falls back
// to the default ByokCreditsPer1KTokens.
func (s Spend) CreditEquivalentAt(ratePer1K float64) float64 {
	if s.BookedCreditEquivalent || s.Credits > 0 || s.EstimatedCredits < 0 {
		return s.Credits
	}
	if ratePer1K <= 0 {
		ratePer1K = ByokCreditsPer1KTokens
	}
	return float64(s.InputTokens+s.OutputTokens) / 1000 * ratePer1K
}

// estimateHeadroom pads the historical median so an estimated envelope
// isn't sized right at the typical cost — a feature a bit above the median
// still finishes without a top-up.
const estimateHeadroom = 1.25

// TurnReserveCredits is one agent turn's worth of credits (sized to a
// mid-tier agentic turn — a whole tool-using loop, not one completion).
// Budget enforcement runs between turns, so a cap below this cannot be
// held: the first turn blows through it anyway. Stage budgets are
// floored at it and top-ups raise by at least it. Overridable per engine
// (Config.TurnReserve); this is the default.
const TurnReserveCredits = 30

// MinEnvelope floors every estimated envelope. Estimation signals skew
// low — a scribe guesses from the spec without seeing the agent's real
// exploration cost, and a thin history medians over unrepresentative
// features — and an undersized envelope gates a stage instantly, which
// costs a human round-trip. Estimates only; an explicit envelope the
// user chose is honored as given, and (0,0) still means unbudgeted.
const MinEnvelope = 150

// roundUpTo10 rounds a credit figure up to a tidy multiple of 10.
func roundUpTo10(v float64) float64 { return math.Ceil(v/10) * 10 }

// topUpResumeTurns sizes RaisedEnvelope's resume floor: a top-up
// guarantees the gated stage at least this many agent turns of fresh
// budget. One turn is not enough — enforcement runs between turns, so a
// stage resumed with a single turn's worth does that one turn and
// re-gates immediately, asking the human again after every turn.
const topUpResumeTurns = 2

// EnvelopeFloor is the smallest envelope worth setting given a work
// item's spend so far: spend plus the top-up resume headroom. An
// envelope below it gates the next agent turn immediately (or asks
// again after every turn), so explicit raises are validated against it.
func EnvelopeFloor(spent float64) float64 {
	return spent + topUpResumeTurns*TurnReserveCredits
}

// RaisedEnvelope returns the envelope a top-up should raise the work
// item to, given its total spend so far. It takes the largest of three
// corrections:
//
//   - rederive: what the envelope would have been estimated at had the
//     spend been foreseen — spent padded with the estimate headroom, so
//     an envelope that proved undersized grows in proportion to the
//     real cost.
//   - resume floor: spend plus topUpResumeTurns agent turns, so the
//     resumed stage has real multi-turn headroom even when the rederive
//     padding amounts to less than a turn.
//   - at least one agent turn (TurnReserveCredits) over the old
//     envelope — a raise smaller than a turn cannot be held anyway.
//
// The result never shrinks the envelope and is rounded up to a tidy 10.
func (b Budget) RaisedEnvelope(spent float64) float64 {
	if b.Envelope <= 0 {
		return float64(b.Envelope) // unbudgeted stays unbudgeted
	}
	env := float64(b.Envelope)
	raised := math.Max(spent*estimateHeadroom, EnvelopeFloor(spent))
	return roundUpTo10(math.Max(raised, env+TurnReserveCredits))
}
