package ui

// App is what the UI says of the program it serves, handed to it by that
// program: the UI itself names no program. The zero App names nothing: a
// header shows its title alone, no variable changes the look, the menu's
// layout is not kept, and output that is cut names no way to see it all.
type App struct {
	Name string // in headers and on the menu's path, such as fleetmgr
	// PlainEnv is a variable that, set and not empty, makes the output
	// plain, as NO_COLOR does; ThemeEnv one that picks the theme, light or
	// dark, over what the terminal says.
	PlainEnv, ThemeEnv string
	// StateDir is where the menu's layout is kept, in a file named menu.
	StateDir string
	// FullOutput is what shows all of a command's output, such as --verbose,
	// named where the output is cut.
	FullOutput string
}

// title is a header's text: the program's name, then the title.
func (self App) title(sep, title string) string {
	if self.Name == "" {
		return title
	}
	return self.Name + " " + sep + " " + title
}
