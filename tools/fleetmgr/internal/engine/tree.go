package engine

// The command tree, as data: the flows give its commands by their paths;
// these describe the commands in between and the order the menu shows them
// in.

// Group describes an intermediate command, such as "host". Title names it
// in the menu as a task, short enough for a row; About says what its
// commands are for, in the menu's guide and in --help.
type Group struct{ Title, About string }

// Groups describes the intermediate commands by name.
type Groups map[string]Group

// Section is one part of the menu `fleetmgr` shows when run alone.
type Section struct {
	Name  string
	Flows []*Flow
}
