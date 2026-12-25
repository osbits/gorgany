package core

import "testing"

type someController struct{ IController }

// TestAddControllerAdds: on a copy of the slice, it added nothing.
func TestAddControllerAdds(t *testing.T) {
	var controllers Controllers
	controllers.AddController(someController{})
	controllers.AddController(someController{})
	if len(controllers) != 2 {
		t.Fatalf("%d controllers, want 2", len(controllers))
	}
}
