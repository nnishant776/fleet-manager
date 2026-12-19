package engine

import "errors"

// Start starts a child through the run's runner, after the watchers have
// seen it, as they see every command; if it fails, their hints are said.
// It is not shown: the caller says what it started. It is not tied to the
// run's context, so that an interrupted run can still use it while it puts
// back what it changed: stop it with Stop, from the flow's cleanup or AtEnd.
func (self *Ctx) Start(s Spec) (Child, error) {
	st, ok := self.Runner.(Starter)
	if !ok {
		return nil, errors.New("this runner cannot start a command that keeps running")
	}
	var hints []func(Result) string
	for _, w := range watchers {
		if h := w(self, s); h != nil {
			hints = append(hints, h)
		}
	}
	ch, err := st.Start(s)
	if err != nil {
		res := Result{Code: -1, Stderr: err.Error()}
		var se *StartError
		if errors.As(err, &se) {
			res = se.Result
		}
		for _, h := range hints {
			if msg := h(res); msg != "" {
				self.UI.Note(msg)
			}
		}
	}
	return ch, err
}
