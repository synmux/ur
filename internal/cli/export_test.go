package cli

import "time"

// SetLateAnswerWait changes how long URnetwork gets to say which device it made after
// the user has cancelled.
func (app *App) SetLateAnswerWait(wait time.Duration) { app.lateAnswerWait = wait }
