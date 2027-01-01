package files

import "os"

func platformHidden(os.FileInfo) bool { return false }
