package scheduler

import (
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/scheduler/types"
	"github.com/juanMaAV92/go-utils/internal/awstest"
	"github.com/juanMaAV92/go-utils/internal/logtest"
	"github.com/juanMaAV92/go-utils/logger"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/codes"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
)

func TestMain(m *testing.M) { awstest.Main(m) }

const (
	role   = "arn:aws:iam::000000000000:role/r"
	lambda = "arn:aws:lambda:us-east-1:000000000000:function:f"
)

func open(t *testing.T, log logger.Logger) *Scheduler {
	t.Helper()
	s, err := New(t.Context(), Config{Region: "us-east-1", Endpoint: awstest.Endpoint(t), RoleArn: role}, log)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func config(change ...func(*ScheduleConfig)) ScheduleConfig {
	c := ScheduleConfig{Name: "n", ScheduleTime: time.Now().Add(time.Hour), Target: &LambdaTarget{LambdaArn: lambda, Payload: map[string]string{"a": "hunter2"}}}
	for _, fn := range change {
		fn(&c)
	}
	return c
}

func TestConfigFromEnv(t *testing.T) {
	_, err := ConfigFromEnv("SCHEDULER")
	if err == nil || !strings.Contains(err.Error(), "SCHEDULER_REGION") || !strings.Contains(err.Error(), "SCHEDULER_ROLE_ARN") {
		t.Errorf("got %v", err)
	}
	for _, cfg := range []Config{{Region: "us-east-1"}, {RoleArn: role}} {
		if _, err := New(t.Context(), cfg, nil); err == nil {
			t.Errorf("%+v was accepted", cfg)
		}
	}
}

func TestSchedule_Lifecycle(t *testing.T) {
	log := &logtest.Recorder{}
	s := open(t, log)
	cfg := config(func(c *ScheduleConfig) {
		c.Name = awstest.Name(t)
		c.Timezone = "America/Bogota"
		c.Description, c.Tags = "reminder", map[string]string{"b": "2", "a": "1"}
	})
	created, err := s.CreateSchedule(t.Context(), cfg)
	if err != nil || created.ScheduleName != cfg.Name || created.ScheduleArn == "" {
		t.Fatalf("got %+v, %v", created, err)
	}
	info, err := s.GetSchedule(t.Context(), cfg.Name, "")
	if err != nil {
		t.Fatal(err)
	}
	if info.Name != cfg.Name || info.Arn != created.ScheduleArn || info.State != "ENABLED" || info.GroupName != DefaultGroupName {
		t.Errorf("got %+v", info)
	}
	if !info.ScheduleTime.Equal(cfg.ScheduleTime.Truncate(time.Second)) || info.ScheduleTime.Location().String() != "America/Bogota" {
		t.Errorf("got %s, want %s", info.ScheduleTime, cfg.ScheduleTime)
	}
	cfg.Disabled, cfg.ScheduleTime = true, cfg.ScheduleTime.Add(time.Hour)
	if _, err := s.UpdateSchedule(t.Context(), cfg); err != nil {
		t.Fatal(err)
	}
	info, err = s.GetSchedule(t.Context(), cfg.Name, DefaultGroupName)
	if err != nil || info.State != "DISABLED" || !info.ScheduleTime.Equal(cfg.ScheduleTime.Truncate(time.Second)) {
		t.Errorf("got %+v, %v", info, err)
	}
	if err := s.DeleteSchedule(t.Context(), cfg.Name, ""); err != nil {
		t.Error(err)
	}
}

func TestErrors(t *testing.T) {
	log := &logtest.Recorder{}
	s := open(t, log)
	cfg := config(func(c *ScheduleConfig) { c.Name = awstest.Name(t) })
	_, update := s.UpdateSchedule(t.Context(), cfg)
	_, get := s.GetSchedule(t.Context(), cfg.Name, "")
	for name, err := range map[string]error{"update": update, "get": get, "delete": s.DeleteSchedule(t.Context(), cfg.Name, "")} {
		if !errors.Is(err, ErrNotFound) {
			t.Errorf("%s: got %v", name, err)
		}
	}
	if _, err := s.CreateSchedule(t.Context(), cfg); err != nil {
		t.Fatal(err)
	}
	if _, err := s.CreateSchedule(t.Context(), cfg); !errors.Is(err, ErrAlreadyExists) {
		t.Errorf("got %v", err)
	}
	if n := len(log.Entries(logger.ErrorLevel)); n != 0 {
		t.Errorf("they are not failures: %s", log.Text())
	}
	_ = s.DeleteSchedule(t.Context(), cfg.Name, "")
}

func build(t *testing.T, cfg ScheduleConfig) *schedule {
	t.Helper()
	out, err := cfg.build(role)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func TestInput_Timezone(t *testing.T) {
	at := time.Date(2090, 1, 2, 15, 0, 0, 0, time.UTC)
	for zone, want := range map[string]string{"": "at(2090-01-02T15:00:00)", "America/Bogota": "at(2090-01-02T10:00:00)"} {
		got := build(t, config(func(c *ScheduleConfig) { c.ScheduleTime, c.Timezone = at, zone }))
		if got.expression != want || (zone != "" && got.timezone != zone) || (zone == "" && got.timezone != "UTC") {
			t.Errorf("got %s in %s", got.expression, got.timezone)
		}
	}
}

func TestInput_Tags(t *testing.T) {
	tags := map[string]string{"c": "3", "a": "1", "b": "2", "d": "4"}
	for range 50 {
		got := build(t, config(func(c *ScheduleConfig) { c.Description, c.Tags = "text", tags }))
		if got.description != "text [a=1, b=2, c=3, d=4]" {
			t.Fatalf("got %q", got.description)
		}
	}
	if got := build(t, config(func(c *ScheduleConfig) { c.Tags = map[string]string{"a": "1"} })); got.description != "[a=1]" {
		t.Errorf("got %q", got.description)
	}
	if got := build(t, config(func(c *ScheduleConfig) { c.Description = strings.Repeat("ñ", 512) })); len([]rune(got.description)) != 512 {
		t.Error("512 characters fit")
	}
}

func TestInput_Completion(t *testing.T) {
	for keep, want := range map[bool]types.ActionAfterCompletion{false: types.ActionAfterCompletionDelete, true: types.ActionAfterCompletionNone} {
		got := build(t, config(func(c *ScheduleConfig) { c.KeepAfterCompletion = keep }))
		if create, update := got.create(), got.update(); create.ActionAfterCompletion != want || update.ActionAfterCompletion != want {
			t.Errorf("%t: got %s and %s", keep, create.ActionAfterCompletion, update.ActionAfterCompletion)
		}
	}
}

func TestInput_CreateAndUpdateAreEqual(t *testing.T) {
	got := build(t, config(func(c *ScheduleConfig) { c.Disabled, c.FlexibleTimeWindowMinutes, c.GroupName = true, 15, "g" }))
	create, update := got.create(), got.update()
	if create.State != types.ScheduleStateDisabled || update.State != create.State || aws.ToString(create.GroupName) != "g" || aws.ToString(update.GroupName) != "g" {
		t.Errorf("got %+v and %+v", create, update)
	}
	if create.FlexibleTimeWindow.Mode != types.FlexibleTimeWindowModeFlexible || aws.ToInt32(update.FlexibleTimeWindow.MaximumWindowInMinutes) != 15 {
		t.Errorf("got %+v", create.FlexibleTimeWindow)
	}
	if aws.ToString(create.Target.Input) != `{"a":"hunter2"}` || aws.ToString(create.Target.RoleArn) != role || aws.ToString(update.Target.Arn) != lambda {
		t.Errorf("got %+v", create.Target)
	}
}

func TestInput_RetryPolicy(t *testing.T) {
	for name, tc := range map[string]struct {
		policy        *RetryPolicy
		attempts, age int32
	}{
		"default":    {nil, 3, 3600},
		"no retries": {&RetryPolicy{}, 0, 3600},
		"given":      {&RetryPolicy{MaxAttempts: 185, MaxEventAgeSecs: 86400}, 185, 86400},
	} {
		got := build(t, config(func(c *ScheduleConfig) { c.Target = LambdaTarget{LambdaArn: lambda, RetryPolicy: tc.policy} })).target.RetryPolicy
		if aws.ToInt32(got.MaximumRetryAttempts) != tc.attempts || aws.ToInt32(got.MaximumEventAgeInSeconds) != tc.age {
			t.Errorf("%s: got %d, %d", name, *got.MaximumRetryAttempts, *got.MaximumEventAgeInSeconds)
		}
	}
}

func TestInput_Rejects(t *testing.T) {
	retry := func(p RetryPolicy) func(*ScheduleConfig) {
		return func(c *ScheduleConfig) { c.Target = &LambdaTarget{LambdaArn: lambda, RetryPolicy: &p} }
	}
	var none *LambdaTarget
	for name, change := range map[string]func(*ScheduleConfig){
		"no name":         func(c *ScheduleConfig) { c.Name = "" },
		"name":            func(c *ScheduleConfig) { c.Name = "a b" },
		"long name":       func(c *ScheduleConfig) { c.Name = strings.Repeat("a", 65) },
		"no time":         func(c *ScheduleConfig) { c.ScheduleTime = time.Time{} },
		"past":            func(c *ScheduleConfig) { c.ScheduleTime = time.Now().Add(-time.Minute) },
		"zone":            func(c *ScheduleConfig) { c.Timezone = "Mars/Base" },
		"no target":       func(c *ScheduleConfig) { c.Target = nil },
		"nil target":      func(c *ScheduleConfig) { c.Target = none },
		"no arn":          func(c *ScheduleConfig) { c.Target = &LambdaTarget{} },
		"payload":         func(c *ScheduleConfig) { c.Target = &LambdaTarget{LambdaArn: lambda, Payload: make(chan int)} },
		"window":          func(c *ScheduleConfig) { c.FlexibleTimeWindowMinutes = 1441 },
		"negative window": func(c *ScheduleConfig) { c.FlexibleTimeWindowMinutes = -1 },
		"attempts":        retry(RetryPolicy{MaxAttempts: 186}),
		"negative":        retry(RetryPolicy{MaxAttempts: -1}),
		"short age":       retry(RetryPolicy{MaxEventAgeSecs: 59}),
		"long age":        retry(RetryPolicy{MaxEventAgeSecs: 86401}),
		"long description": func(c *ScheduleConfig) {
			c.Description = strings.Repeat("a", 510)
			c.Tags = map[string]string{"a": "b"}
		},
	} {
		if _, err := config(change).build(role); err == nil {
			t.Errorf("%s: it was accepted", name)
		}
	}
}

func TestNewWebhookSchedule(t *testing.T) {
	at := time.Now().Add(time.Hour)
	got := build(t, NewWebhookSchedule("n", "d", "g", at, lambda, "https://x/y", "POST", map[string]int{"id": 7}))
	want := `{"body":{"id":7},"headers":{"Content-Type":"application/json"},"method":"POST","url":"https://x/y"}`
	if aws.ToString(got.target.Input) != want || got.name != "n" || got.group != "g" || got.description != "d" {
		t.Errorf("got %+v with %s", got, aws.ToString(got.target.Input))
	}
}

func record(t *testing.T) *tracetest.InMemoryExporter {
	t.Helper()
	spans := tracetest.NewInMemoryExporter()
	before := otel.GetTracerProvider()
	otel.SetTracerProvider(sdktrace.NewTracerProvider(sdktrace.WithSyncer(spans)))
	t.Cleanup(func() { otel.SetTracerProvider(before) })
	return spans
}

func TestSpans_WithoutThePayload(t *testing.T) {
	spans, log := record(t), &logtest.Recorder{}
	s := open(t, log)
	cfg := config(func(c *ScheduleConfig) { c.Name = awstest.Name(t) })
	if _, err := s.CreateSchedule(t.Context(), cfg); err != nil {
		t.Fatal(err)
	}
	_, err := s.CreateSchedule(t.Context(), cfg)
	_ = s.DeleteSchedule(t.Context(), cfg.Name, "")
	got := spans.GetSpans()
	if len(got) != 3 || got[0].Name != "scheduler.create" || got[2].Name != "scheduler.delete" || got[0].Status.Code != codes.Unset || got[1].Status.Code != codes.Error {
		t.Fatalf("got %+v", got)
	}
	attrs := map[string]string{}
	for _, a := range got[0].Attributes {
		attrs[string(a.Key)] = a.Value.String()
	}
	if attrs["schedule.name"] != cfg.Name || attrs["schedule.group"] != DefaultGroupName || attrs["schedule.time"] != cfg.ScheduleTime.Format(time.RFC3339) {
		t.Errorf("got %v", attrs)
	}
	if text := fmt.Sprintf("%v %s %+v", err, log.Text(), got); strings.Contains(text, "hunter2") {
		t.Errorf("got %s", text)
	}
}
