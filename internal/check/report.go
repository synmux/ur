package check

import (
	"slices"
	"time"
)

// Outcome says in a word how a check went. Its text is for other programs too.
type Outcome string

// The outcomes of a check.
const (
	// Works means that every answer was a good one. A single try without an answer
	// doesn't change that, because it can be the fault of the person who carried it.
	Works Outcome = "ok"
	// Unsteady means that there were good answers, but too many tries without one.
	Unsteady Outcome = "unsteady"
	// WrongAnswer means that a website answered at least once with a status that isn't
	// one for success.
	WrongAnswer Outcome = "http_error"
	// Unreachable means that there was never an answer.
	Unreachable Outcome = "no_answer"
	// Unchecked means that nobody was there to try, or not for long enough, which says
	// nothing about the target.
	Unchecked Outcome = "not_checked"
)

// Report is how a target did from one place.
type Report struct {
	Tries []Try
	// HasLookup means that the first try that got anywhere could take longer than the
	// others, because it had to look up the name.
	HasLookup bool
	// Obstacle is why nobody could try, or why nobody could any more after some tries.
	// Without one, the tries say how it went.
	Obstacle error
}

// Outcome sums up the tries.
func (report Report) Outcome() Outcome {
	switch {
	case report.Obstacle != nil:
		return Unchecked
	case len(report.answered()) == 0:
		return Unreachable
	case report.WrongAnswers() > 0:
		return WrongAnswer
	case report.Failures() >= enoughFailures:
		return Unsteady
	}
	return Works
}

// Problem is why there was no answer or no try, and nil if there was an answer.
func (report Report) Problem() error {
	switch {
	case report.Obstacle != nil:
		return report.Obstacle
	case len(report.answered()) > 0 || len(report.Tries) == 0:
		return nil
	}
	return report.Tries[len(report.Tries)-1].Problem
}

// Typical returns the try to show for all of them: the first one with a wrong answer,
// or else the first one with an answer, or else the last one. Its times are the usual
// ones instead of its own.
func (report Report) Typical() Try {
	answered := report.answered()
	shown, isTimed := Try{Problem: report.Problem()}, Try.hasConnected
	if len(answered) > 0 {
		shown, isTimed = answered[0], Try.hasAnswer
		if wrong := slices.IndexFunc(answered, Try.isWrong); wrong >= 0 {
			shown = answered[wrong]
		}
	}
	timed := choose(report.Tries, isTimed)
	if report.HasLookup && len(timed) > 1 {
		timed = timed[1:]
	}
	shown.Connect = median(timed, func(try Try) time.Duration { return try.Connect })
	shown.Answer = median(timed, func(try Try) time.Duration { return try.Answer })
	return shown
}

// Failures returns how many tries had no answer.
func (report Report) Failures() int { return len(report.Tries) - len(report.answered()) }

// WrongAnswers returns how many tries had an answer that wasn't one for success.
func (report Report) WrongAnswers() int {
	count := 0
	for _, try := range report.answered() {
		if try.isWrong() {
			count++
		}
	}
	return count
}

func (report Report) answered() []Try { return choose(report.Tries, Try.hasAnswer) }

func (try Try) hasAnswer() bool { return try.Problem == nil }

func (try Try) hasConnected() bool { return try.Connect > 0 }

// isWrong reports whether a website answered with something else than success. A
// target that only connects has no status.
func (try Try) isWrong() bool {
	return try.StatusCode != 0 && (try.StatusCode < 200 || try.StatusCode > 299)
}

// choose returns the tries that fit.
func choose(tries []Try, fits func(Try) bool) []Try {
	return slices.DeleteFunc(slices.Clone(tries), func(try Try) bool { return !fits(try) })
}

// median returns the middle one of some times, or the mean of the middle two. It is zero
// without any.
func median(tries []Try, read func(Try) time.Duration) time.Duration {
	if len(tries) == 0 {
		return 0
	}
	times := make([]time.Duration, 0, len(tries))
	for _, try := range tries {
		times = append(times, read(try))
	}
	slices.Sort(times)
	middle := len(times) / 2
	if len(times)%2 == 1 {
		return times[middle]
	}
	return (times[middle-1] + times[middle]) / 2
}
