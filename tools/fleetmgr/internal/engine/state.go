package engine

// State is the run's own value of T, for a flow that keeps what its steps
// find in a struct of its own rather than in Values: made, zero, the first
// time a step asks for it, and the same one for every step after it, until
// the run ends. The struct is the flow's per-run state; its steps are its
// methods (Method).
func State[T any](x *Ctx) *T {
	key := (*T)(nil)
	if s, ok := x.state[key]; ok {
		return s.(*T)
	}
	s := new(T)
	if x.state == nil {
		x.state = map[any]any{}
	}
	x.state[key] = s
	return s
}

// Method is a step's work done by a method of the flow's state, T (State):
// Documented(Method((*hostReboot).checkBefore), …).
func Method[T any](m func(*T, *Ctx) error) func(*Ctx) error {
	return func(x *Ctx) error { return m(State[T](x), x) }
}
