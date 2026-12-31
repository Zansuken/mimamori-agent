package drive

// onlyItsUser: no folder is one of the user's alone that `mima` can tell on Windows (its access lists are not read), so
// no place outside its own folder is used there.
func onlyItsUser(string) bool { return false }

// withoutWaiting: a file of a folder is never a pipe there.
const withoutWaiting = 0

// isNotFolder: Windows says that such a path isn't there.
func isNotFolder(error) bool { return false }
