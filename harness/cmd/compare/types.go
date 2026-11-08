package main

import (
	"coderefinery/harness/internal/fixture"
	"coderefinery/harness/internal/matrix"
)

// Case and Run are the shared harness types (internal/matrix, internal/fixture).
type (
	Case = matrix.Case
	Run  = fixture.Run
)
