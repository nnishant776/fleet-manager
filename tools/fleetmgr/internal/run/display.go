package run

// Display is the line a person reads for s: what they would type, after
// cd DIR && when it runs in another folder, with a note of what goes on its
// stdin. What is on stdin, the hidden environment and the hidden files are
// never on it. A dry run's line leaves out the arguments that matter to a
// live run only (Spec.LiveOnly).
func Display(s Spec, dryRun bool) string {
	if dryRun && len(s.LiveOnly) > 0 {
		var kept []string
		for i, a := range s.Args {
			if !s.LiveOnly[i] {
				kept = append(kept, a)
			}
		}
		s.Args = kept
	}
	line := s.String()
	if s.Dir != "" && s.Dir != "." {
		line = "cd " + Quote(s.Dir) + " && " + line
	}
	if s.StdinNote != "" {
		line += "   # " + s.StdinNote + " on stdin"
	}
	return line
}
