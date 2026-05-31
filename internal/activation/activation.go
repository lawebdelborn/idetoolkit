// Package activation implements the IdealistaToolkit licence/activation
// system (Sprint D, owner spec 25-05-2026).
//
// Model
// -----
// The binary embeds 20 "main code groups" (see codes_gen.go). Each group
// has one main code (shown to the user on the activation card so they can
// ask Salvatore for an activation key) and 5 derived codes — one per
// validity period: 1 day, 1 week, 1 month, 3 months, 1 year.
//
// To activate, the user enters a 6-digit code in the activation card.
// The package validates it against the derived codes of the CURRENT main
// (the one whose index is stored in the activation state).
//
// State machine (current_main_index, activated_at, period)
//
//   inactive  ── ValidateAndSave(code) ──▶  active(period)
//      ▲                                       │
//      │       Delete()  (cancel, same main)   │
//      ├───────────────────────────────────────┘
//      │
//      │       Expire() (period elapsed → rotate to NEW random main)
//      └─── inactive (different current_main_index)
//
// Persistence
// -----------
// Marshalled as JSON and stored in the OS keyring via go-keyring under
// service "IdealistaToolkit", key "activation_state". On Windows this is
// DPAPI-encrypted, so the state file on disk is unreadable by other users
// and unportable to other machines.
package activation

import (
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"strings"
	"time"

	"github.com/zalando/go-keyring"
)

// keyringService is shared with internal/config so all secrets live under
// the same OS keychain bucket. Don't change without migrating users.
const (
	keyringService = "IdealistaToolkit"
	keyringKey     = "activation_state"

	// MaxAttempts is the failed-validation limit before the app locks
	// (only the secret unlock button releases it).
	MaxAttempts = 3
)

// State is what we persist. JSON-encoded into the keyring value.
//
// MainIndex: 0..len(Codes)-1; which main code group is currently shown.
// Activated, ActivatedAt, Period: only set when the user successfully
// activated. ExpiresAt is computed from ActivatedAt + PeriodDays.
// AttemptsRemaining: counts down on each failed Test/Save.
// Locked: true once attempts hit 0; resets only via secret unlock.
type State struct {
	MainIndex         int       `json:"mainIndex"`
	Activated         bool      `json:"activated"`
	ActivatedAt       time.Time `json:"activatedAt,omitempty"`
	Period            string    `json:"period,omitempty"`
	AttemptsRemaining int       `json:"attemptsRemaining"`
	Locked            bool      `json:"locked"`
}

// PublicState is the frontend-facing snapshot. Never exposes raw indexes
// or attempt counters Salvatore prefers to keep internal.
type PublicState struct {
	MainCode          string    `json:"mainCode"`           // the 6-digit code the user must look up
	Activated         bool      `json:"activated"`
	Period            string    `json:"period,omitempty"`   // "1day", "1week", ...
	PeriodLabel       string    `json:"periodLabel,omitempty"` // "1 mes", "1 año", ...
	ExpiresAt         time.Time `json:"expiresAt,omitempty"`
	TimeRemainingDays int       `json:"timeRemainingDays,omitempty"`
	AttemptsRemaining int       `json:"attemptsRemaining"`
	Locked            bool      `json:"locked"`
}

// TestResult is what Test() returns to the frontend.
type TestResult struct {
	Valid       bool   `json:"valid"`
	Period      string `json:"period,omitempty"`      // matched period if valid
	PeriodLabel string `json:"periodLabel,omitempty"` // human-readable
	Reason      string `json:"reason,omitempty"`      // failure reason for the user
}

// LoadOrInit returns the current state, creating a fresh inactive state
// (with a random main index) on first use or if the stored blob is corrupt.
// Also handles automatic expiry: if the active period has elapsed, the
// state is rotated to a new random main and saved before being returned.
func LoadOrInit() (*State, error) {
	s, err := load()
	if err != nil {
		// First run, missing key, or corrupt blob — start fresh.
		s = freshState()
		if saveErr := save(s); saveErr != nil {
			return nil, fmt.Errorf("save fresh state: %w", saveErr)
		}
		return s, nil
	}

	// Auto-expire & rotate if needed.
	if s.Activated && hasExpired(s) {
		s = rotateOnExpiry(s)
		if saveErr := save(s); saveErr != nil {
			return nil, fmt.Errorf("save rotated state: %w", saveErr)
		}
	}

	return s, nil
}

// Test validates `code` against the current main group's derived codes
// WITHOUT persisting activation. Decrements attempts on failure and
// triggers lock when attempts hit 0. Returns matched period if valid.
func Test(code string) (TestResult, error) {
	code = strings.TrimSpace(code)

	s, err := LoadOrInit()
	if err != nil {
		return TestResult{}, err
	}
	if s.Activated {
		return TestResult{Valid: false, Reason: "Already activated"}, nil
	}
	if s.Locked {
		return TestResult{Valid: false, Reason: "Locked — use the unlock control"}, nil
	}
	if len(code) != 6 {
		return TestResult{Valid: false, Reason: "Code must be 6 digits"}, nil
	}

	period, ok := matchDerived(Codes[s.MainIndex], code)
	if !ok {
		// Decrement attempts, persist, and bubble up the failure.
		s.AttemptsRemaining = max0(s.AttemptsRemaining - 1)
		if s.AttemptsRemaining == 0 {
			s.Locked = true
		}
		if saveErr := save(s); saveErr != nil {
			return TestResult{}, fmt.Errorf("persist attempt count: %w", saveErr)
		}
		reason := fmt.Sprintf("Invalid code — %d attempt(s) remaining", s.AttemptsRemaining)
		if s.Locked {
			reason = "Locked — too many invalid attempts"
		}
		return TestResult{Valid: false, Reason: reason}, nil
	}

	return TestResult{
		Valid:       true,
		Period:      period,
		PeriodLabel: PeriodLabel(period),
	}, nil
}

// Save validates AND activates. Side-effect: sets Activated=true,
// ActivatedAt=now, Period=matched, resets attempts to MaxAttempts.
// Returns the matched period if successful.
func Save(code string) (TestResult, error) {
	r, err := Test(code)
	if err != nil || !r.Valid {
		return r, err
	}

	s, err := LoadOrInit()
	if err != nil {
		return TestResult{}, err
	}
	s.Activated = true
	s.ActivatedAt = time.Now().UTC()
	s.Period = r.Period
	s.AttemptsRemaining = MaxAttempts
	s.Locked = false
	if err := save(s); err != nil {
		return TestResult{}, fmt.Errorf("persist activated state: %w", err)
	}
	return r, nil
}

// Delete cancels the current activation (clears Activated/Period/etc.) but
// PRESERVES the same MainIndex — owner spec: the user keeps seeing the
// same main code so they can ask Salvatore for another period derivative
// without rotating the main. Only natural expiry rotates the main.
func Delete() error {
	s, err := LoadOrInit()
	if err != nil {
		return err
	}
	s.Activated = false
	s.ActivatedAt = time.Time{}
	s.Period = ""
	s.AttemptsRemaining = MaxAttempts
	s.Locked = false
	// MainIndex unchanged on purpose.
	return save(s)
}

// SecretUnlock clears the lock + resets attempts. Used by the invisible
// secret button when the user got locked out after 3 fails.
func SecretUnlock() error {
	s, err := LoadOrInit()
	if err != nil {
		return err
	}
	s.Locked = false
	s.AttemptsRemaining = MaxAttempts
	return save(s)
}

// Public returns the frontend-safe snapshot built from the persisted state.
// Calls LoadOrInit so expiry rotation happens at observation time.
func Public() (PublicState, error) {
	s, err := LoadOrInit()
	if err != nil {
		return PublicState{}, err
	}
	out := PublicState{
		MainCode:          Codes[s.MainIndex].Main,
		Activated:         s.Activated,
		Period:            s.Period,
		AttemptsRemaining: s.AttemptsRemaining,
		Locked:            s.Locked,
	}
	if s.Activated {
		out.PeriodLabel = PeriodLabel(s.Period)
		out.ExpiresAt = s.ActivatedAt.Add(time.Duration(PeriodDays(s.Period)) * 24 * time.Hour)
		remaining := time.Until(out.ExpiresAt)
		out.TimeRemainingDays = int(remaining.Hours() / 24)
		if out.TimeRemainingDays < 0 {
			out.TimeRemainingDays = 0
		}
	}
	return out, nil
}

// --- internals -------------------------------------------------------------

func matchDerived(g MainCodeGroup, code string) (period string, ok bool) {
	for p, c := range g.Derived {
		if c == code {
			return p, true
		}
	}
	return "", false
}

func hasExpired(s *State) bool {
	if !s.Activated {
		return false
	}
	days := PeriodDays(s.Period)
	if days <= 0 {
		return false
	}
	expiresAt := s.ActivatedAt.Add(time.Duration(days) * 24 * time.Hour)
	return time.Now().After(expiresAt)
}

func rotateOnExpiry(s *State) *State {
	newIdx := pickDifferentIndex(s.MainIndex)
	return &State{
		MainIndex:         newIdx,
		Activated:         false,
		ActivatedAt:       time.Time{},
		Period:            "",
		AttemptsRemaining: MaxAttempts,
		Locked:            false,
	}
}

func pickDifferentIndex(current int) int {
	if len(Codes) <= 1 {
		return 0
	}
	for {
		n, err := rand.Int(rand.Reader, big.NewInt(int64(len(Codes))))
		if err != nil {
			// Fallback: bump by 1 (deterministic, still safe).
			return (current + 1) % len(Codes)
		}
		idx := int(n.Int64())
		if idx != current {
			return idx
		}
	}
}

func freshState() *State {
	idx := pickRandomIndex()
	return &State{
		MainIndex:         idx,
		Activated:         false,
		AttemptsRemaining: MaxAttempts,
		Locked:            false,
	}
}

func pickRandomIndex() int {
	n, err := rand.Int(rand.Reader, big.NewInt(int64(len(Codes))))
	if err != nil {
		return 0
	}
	return int(n.Int64())
}

func load() (*State, error) {
	raw, err := keyring.Get(keyringService, keyringKey)
	if err != nil {
		if errors.Is(err, keyring.ErrNotFound) {
			return nil, err
		}
		return nil, fmt.Errorf("keyring get: %w", err)
	}
	var s State
	if err := json.Unmarshal([]byte(raw), &s); err != nil {
		return nil, fmt.Errorf("unmarshal state: %w", err)
	}
	// Defensive bounds check: an out-of-range MainIndex from an older
	// generation would crash on first access. Snap to 0 and clear activation.
	if s.MainIndex < 0 || s.MainIndex >= len(Codes) {
		s.MainIndex = 0
		s.Activated = false
	}
	return &s, nil
}

func save(s *State) error {
	b, err := json.Marshal(s)
	if err != nil {
		return fmt.Errorf("marshal state: %w", err)
	}
	return keyring.Set(keyringService, keyringKey, string(b))
}

func max0(x int) int {
	if x < 0 {
		return 0
	}
	return x
}
