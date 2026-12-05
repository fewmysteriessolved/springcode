package sections

import (
	"reflect"
	"testing"

	"github.com/charmbracelet/lipgloss"

	"github.com/fewmysteriessolved/springcode/internal/ui/palette"
)

func TestRestyleSections(t *testing.T) {
	spring, _ := palette.Lookup("spring")
	t.Cleanup(func() { palette.Apply(spring) })
	crush, _ := palette.Lookup("crush")
	palette.Apply(crush)
	if want := []string{"#FF60FF", "#6B50FF", "#8B75FF", "#4A30D9", "#3A3943"}; !reflect.DeepEqual(logoStops, want) {
		t.Errorf("logoStops = %v", logoStops)
	}
	if want := []string{"#FF60FF", "#6B50FF", "#4A30D9"}; !reflect.DeepEqual(barStops, want) {
		t.Errorf("barStops = %v", barStops)
	}
	if got := highlight.GetForeground(); got != lipgloss.Color("#FF60FF") {
		t.Errorf("highlight = %v", got)
	}
}
