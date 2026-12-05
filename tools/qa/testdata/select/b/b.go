package b

import "example.com/sel/a"

// B is exported.
func B() int { return a.A() }
