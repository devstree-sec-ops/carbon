package server

import (
	"errors"
	"os"
)

func tryLock(*os.File) error { return errors.New("deploys run on the Ubuntu server") }
