package check

import (
	"slices"
	"time"
)

// Outcome says in a word how a check went. Its text is for other programs too.
type Outcome string

// The outcomes of a check.
const (
	// Works means that every answer was a good one. A try without an answer doesn't
	// change that, because it can be the fault of the person who carried it.
	Works Outcome = "ok"
	// WrongAnswer means that a website answered at least once with a status that isn't
	// one for success.
	WrongAnswer Outcome = "http_error"
	// Unreachable means that there was never an answer.
	Unreachable Outcome = "no_answer"
	// Unchecked means that nobody was there to try, which says nothing about the
	// target.
	Unchecked Outcome = "not_checked"
)

// Report is how a target did from one place.
type Report struct {
	Tries []Try
	// Obstacle is why nobody could try. Without one, the tries say how it went.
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
	if len(answered) == 0 {
		return Try{Connect: median(report.Tries, func(try Try) time.Duration { return try.Connect }), Problem: report.Problem()}
	}
	shown := answered[0]
	if wrong := slices.IndexFunc(answered, Try.isWrong); wrong >= 0 {
		shown = answered[wrong]
	}
	timed := answered
	if len(answered) > 1 && report.Tries[0].Problem == nil {
		timed = answered[1:] // the first one had to look up the name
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

func (report Report) answered() []Try {
	return slices.DeleteFunc(slices.Clone(report.Tries), func(try Try) bool { return try.Problem != nil })
}

// isWrong reports whether a website answered with something else than success. A
// target that only connects has no status.
func (try Try) isWrong() bool {
	return try.StatusCode != 0 && (try.StatusCode < 200 || try.StatusCode > 299)
}

// median returns the middle one of the times that were measured, or the mean of the
// middle two.
func median(tries []Try, choose func(Try) time.Duration) time.Duration {
	times := make([]time.Duration, 0, len(tries))
	for _, try := range tries {
		if took := choose(try); took > 0 {
			times = append(times, took)
		}
	}
	if len(times) == 0 {
		return 0
	}
	slices.Sort(times)
	middle := len(times) / 2
	if len(times)%2 == 1 {
		return times[middle]
	}
	return (times[middle-1] + times[middle]) / 2
}
