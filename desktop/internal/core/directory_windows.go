package core

import "os"

func directoryStamp(*os.File) directoryVersion { return directoryVersion{} }
