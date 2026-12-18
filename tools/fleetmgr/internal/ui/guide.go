package ui

// Guide is what the menu shows of a command beside the list: how to run it,
// what it is for, its steps and its flags; or of a group, what it is for and
// its commands. The engine builds it from the flows, the same source as the
// runbooks; ui only draws it.
type Guide struct {
	Usage    string      // such as "fleetmgr host check [HOST]"
	Examples []string    // one per line, with their leading spaces
	About    []string    // paragraphs
	Commands []GuideItem // a group's: Name is a command's title, Text the command
	Steps    []GuideItem // Name is the step's title, Text why it is done
	Flags    []GuideItem // Name is the flag, Text what it takes
	Needs    []string    // tools the command cannot work without
	// StepsNote is said under the steps, such as how to see their commands.
	StepsNote string
}

// GuideItem is a name with a text under it.
type GuideItem struct{ Name, Text string }
