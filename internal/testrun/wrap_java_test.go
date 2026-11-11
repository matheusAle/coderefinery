package testrun

import (
	"reflect"
	"strings"
	"testing"
)

// The words of a gradle command that are test tasks: option values
// (-x, --tests, -p) and cleanTest are not; check and build run their
// project's test.
func TestGradleTestTasksAreTheNamedTestTasks(t *testing.T) {
	argv := strings.Fields("./gradlew -p sub cleanTest test -x integrationTest :app:functionalTest --tests FooTest :lib:build check test")
	want := []gradleTask{{Path: "test", Name: "test", At: 4}, {Path: ":app:functionalTest", Name: "functionalTest", At: 7},
		{Path: ":lib:test", Name: "test", At: -1}}
	if got := gradleTestTasks(argv); !reflect.DeepEqual(got, want) {
		t.Errorf("tasks\n got %+v\nwant %+v", got, want)
	}
	// smoke: no task word, no test task
	if got := gradleTestTasks([]string{"gradle", "--offline"}); len(got) != 0 {
		t.Errorf("%+v", got)
	}
}

// Maven goals and phases are the words that are neither options nor an
// option's value; the integration tests run from pre-integration-test on.
func TestMavenGoalsSkipOptionValues(t *testing.T) {
	argv := strings.Fields("./mvnw -o -pl app -am -P it -D skip=x clean -T 4 verify -Dtest=A")
	if got := mavenGoals(argv); !reflect.DeepEqual(got, []int{9, 12}) {
		t.Errorf("goals %v", got)
	}
	if got := mavenOptions(argv); strings.Join(got, " ") != "./mvnw -o -pl app -am -P it -D skip=x -T 4 -Dtest=A" {
		t.Errorf("options %q", got)
	}
	for command, want := range map[string]bool{"mvn verify": true, "mvn install": true, "mvn -P verify test": false,
		"mvn failsafe:integration-test": true, "mvn test": false} {
		if got := reachesIntegrationTests(strings.Fields(command)); got != want {
			t.Errorf("%s reaches the integration tests: %v", command, got)
		}
	}
}
