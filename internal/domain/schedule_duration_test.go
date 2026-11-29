package domain

import (
	"encoding/json"
	"testing"
)

func TestGlobalScheduleDurationEmptyRoundTrip(t *testing.T) {
	s := DefaultSettings()
	s.ScheduleTransitionMinutes = ptr(45)
	if err := Validate(s); err != nil {
		t.Fatal(err)
	}
	data, err := json.Marshal(s)
	if err != nil {
		t.Fatal(err)
	}
	var restored Settings
	if err := json.Unmarshal(data, &restored); err != nil {
		t.Fatal(err)
	}
	if restored.ScheduleTransitionMinutes == nil || *restored.ScheduleTransitionMinutes != 45 || len(restored.Schedule) != 0 {
		t.Fatalf("duration lost on empty schedule: %s", data)
	}
	copy := restored.Clone()
	*copy.ScheduleTransitionMinutes = 60
	if *restored.ScheduleTransitionMinutes != 45 {
		t.Fatal("clone shares duration pointer")
	}
}

func TestGlobalScheduleDurationLegacyAndBounds(t *testing.T) {
	s := DefaultSettings()
	s.Scenes = []Scene{{Id: "one", Name: "One", Targets: map[string]DisplayTarget{}}}
	s.Schedule = []PlanPoint{{MinuteOfDay: 360, SceneId: "one", TransitionMinutes: 20}, {MinuteOfDay: 720, SceneId: "one", TransitionMinutes: 30}}
	data, err := json.Marshal(s)
	if err != nil {
		t.Fatal(err)
	}
	var restored Settings
	if err := json.Unmarshal(data, &restored); err != nil {
		t.Fatal(err)
	}
	if restored.ScheduleTransitionMinutes != nil || restored.Schedule[0].TransitionMinutes != 20 || restored.Schedule[1].TransitionMinutes != 30 {
		t.Fatal("legacy durations changed during decode")
	}
	for _, value := range []int{-1, 0, 1440, 1441} {
		s.ScheduleTransitionMinutes = ptr(value)
		err := Validate(s)
		if (err == nil) != (value >= 0 && value <= 1440) {
			t.Fatalf("unexpected validation for %d: %v", value, err)
		}
	}
}

func TestScheduleTransitionModes(t *testing.T) {
	s := planFixture()
	s.Schedule = []PlanPoint{
		{MinuteOfDay: 8 * 60, SceneId: "day", TransitionMinutes: 30},
		{MinuteOfDay: 23 * 60, SceneId: "night", TransitionMinutes: 30},
	}

	// "before": 23:00 node finishes at 23:00 (22:30 -> 23:00).
	s.ScheduleTransitionMode = "before"
	if err := Validate(s); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		at       [2]int
		sceneId  string
		progress float64
	}{
		{[2]int{22, 30}, "night", 0},
		{[2]int{22, 45}, "night", 0.5},
		{[2]int{23, 0}, "night", 1},
		{[2]int{7, 30}, "day", 0},
		{[2]int{7, 45}, "day", 0.5},
		{[2]int{8, 0}, "day", 1},
	} {
		p := EvaluatePlan(s, localClock(tc.at[0], tc.at[1], 0))
		if p == nil || p.Scene.Id != tc.sceneId {
			t.Fatalf("at %02d:%02d got %+v", tc.at[0], tc.at[1], p)
		}
		requireEqual(t, p.Progress, tc.progress)
	}

	// "center": 23:00 node spans 22:45 -> 23:15; midpoint at 23:00 is 0.5 without jumping StartsAt.
	s.ScheduleTransitionMode = "center"
	if err := Validate(s); err != nil {
		t.Fatal(err)
	}
	beforeNode := EvaluatePlan(s, localClock(22, 55, 0))
	atNode := EvaluatePlan(s, localClock(23, 0, 0))
	afterNode := EvaluatePlan(s, localClock(23, 5, 0))
	if beforeNode == nil || atNode == nil || afterNode == nil {
		t.Fatal("missing centered plan")
	}
	if !beforeNode.StartsAt.Equal(atNode.StartsAt) || !atNode.StartsAt.Equal(afterNode.StartsAt) {
		t.Fatalf("StartsAt jumped across node: %v / %v / %v", beforeNode.StartsAt, atNode.StartsAt, afterNode.StartsAt)
	}
	requireEqual(t, atNode.Progress, 0.5)
	requireEqual(t, EvaluatePlan(s, localClock(23, 15, 0)).Progress, 1.0)

	// Tight gap + midnight wrap: 23:50 and 00:10 (20 min gap) with 30 min duration must clamp cleanly without overlap.
	s.Schedule = []PlanPoint{
		{MinuteOfDay: 10, SceneId: "night", TransitionMinutes: 30},
		{MinuteOfDay: 23*60 + 50, SceneId: "day", TransitionMinutes: 30},
	}
	if err := Validate(s); err != nil {
		t.Fatal(err)
	}
	// Half of 20 min gap is 10 min -> 23:50 window ends at 00:00; 00:10 window starts at 00:00.
	pMid := EvaluatePlan(s, localClock(0, 0, 0))
	if pMid == nil {
		t.Fatal("missing midnight wrap plan")
	}
	requireEqual(t, pMid.Scene.Id, "night")
	requireEqual(t, pMid.Progress, 0.0)
	pHalf := EvaluatePlan(s, localClock(0, 5, 0))
	requireEqual(t, pHalf.Scene.Id, "night")
	if pHalf.Progress < 0.103999 || pHalf.Progress > 0.104001 {
		t.Fatalf("got %v, want 0.104", pHalf.Progress)
	}

	s.ScheduleTransitionMode = "invalid"
	if err := Validate(s); err == nil {
		t.Fatal("invalid transition mode accepted")
	}
}
