package stage

import "testing"

// TestPromptSizeBuilderRoleScoutStartNamesScout builds a scout start under a role file that names its agent, and checks
// the start names the scout role.
func TestPromptSizeBuilderRoleScoutStartNamesScout(t *testing.T) {
	t.Parallel()
	getenv := stageRoleHome(t, `scout = "scout-agent"`+"\n"+`steelman = "steelman-agent"`+"\n")
	start, err := ScoutStart(getenv, "/repo", "abc1234", "Does Foo call Bar?")
	if err != nil {
		t.Fatalf("ScoutStart: %v", err)
	}
	if start.Role != "scout" {
		t.Fatalf("scout step role = %q, want scout", start.Role)
	}
}

// TestPromptSizeBuilderRoleSteelmanStartNamesSteelman builds a steelman start under a role file that names its agent,
// and checks the start names the steelman role.
func TestPromptSizeBuilderRoleSteelmanStartNamesSteelman(t *testing.T) {
	t.Parallel()
	getenv := stageRoleHome(t, `scout = "scout-agent"`+"\n"+`steelman = "steelman-agent"`+"\n")
	start, err := SteelmanStart(getenv, "/repo", "Draft contract: Intent, R1, P1.")
	if err != nil {
		t.Fatalf("SteelmanStart: %v", err)
	}
	if start.Role != "steelman" {
		t.Fatalf("steelman step role = %q, want steelman", start.Role)
	}
}
