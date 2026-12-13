package main

import "testing"

func TestFormatProviderWarningEscapesWorkflowCommands(t *testing.T) {
	got := formatProviderWarning("F5", "tls failed\nsee %docs\r")
	want := "::warning title=F5::F5: tls failed%0Asee %25docs%0D"
	if got != want {
		t.Fatalf("got %q", got)
	}
}
