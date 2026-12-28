package drive

// onlyItsUser: no folder is one of the user's alone that `mima` can tell on Windows (its access lists are not read), so
// no place outside its own folder is used there.
func onlyItsUser(string) bool { return false }
