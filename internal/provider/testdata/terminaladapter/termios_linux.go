package main

import "golang.org/x/sys/unix"

const termiosRead = unix.TCGETS
const termiosWrite = unix.TCSETS
