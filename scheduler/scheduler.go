// Package scheduler runs something once at a given time, with Amazon EventBridge
// Scheduler.
package scheduler

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/aws/aws-sdk-go-v2/aws"
	awsscheduler "github.com/aws/aws-sdk-go-v2/service/scheduler"
	"github.com/aws/aws-sdk-go-v2/service/scheduler/types"
	"github.com/juanMaAV92/go-utils/internal/awsclient"
	"github.com/juanMaAV92/go-utils/logger"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"
)

// What an empty field means.
const (
	DefaultGroupName = "default"
	DefaultTimezone  = "UTC"
)

const (
	maxDescription = 512
	timeLayout     = "at(2006-01-02T15:04:05)"
)

// Scheduler is a client of EventBridge Scheduler. It is safe for concurrent use.
type Scheduler struct {
	client  *awsscheduler.Client
	roleArn string
	calls   awsclient.Client
}

type options struct{ client []func(*awsscheduler.Options) }

// Option configures New.
type Option func(*options)

// WithClientOptions changes what Config does not cover. It runs last.
func WithClientOptions(fn func(*awsscheduler.Options)) Option {
	return func(o *options) { o.client = append(o.client, fn) }
}

// New creates a Scheduler with the credentials of the environment. It does not connect.
// log is optional.
func New(ctx context.Context, cfg Config, log logger.Logger, opts ...Option) (*Scheduler, error) {
	if cfg.RoleArn == "" {
		return nil, errors.New("scheduler: RoleArn is required")
	}
	var o options
	for _, opt := range opts {
		opt(&o)
	}
	awsCfg, err := awsclient.Load(ctx, cfg.Region)
	if err != nil {
		return nil, err
	}
	client := awsscheduler.NewFromConfig(awsCfg, append([]func(*awsscheduler.Options){func(c *awsscheduler.Options) {
		if cfg.Endpoint != "" {
			c.BaseEndpoint = &cfg.Endpoint
		}
	}}, o.client...)...)
	return &Scheduler{client, cfg.RoleArn, awsclient.Client{
		Log: log, Tracer: otel.Tracer("github.com/juanMaAV92/go-utils/scheduler"), Expected: []error{ErrNotFound, ErrAlreadyExists},
	}}, nil
}

// Client gives direct access to the SDK, for what this package does not cover.
func (s *Scheduler) Client() *awsscheduler.Client { return s.client }

// ScheduleConfig is a schedule that runs once.
type ScheduleConfig struct {
	Name         string // up to 64 letters, digits, "-", "_" or "."
	Description  string
	GroupName    string    // it has to exist; empty is DefaultGroupName
	ScheduleTime time.Time // to the second
	Timezone     string    // of IANA, in which AWS shows it; empty is DefaultTimezone
	// FlexibleTimeWindowMinutes lets AWS run it up to that much later, 1440 at most.
	// 0 is at the exact time.
	FlexibleTimeWindowMinutes int
	Target                    ScheduleTarget
	Disabled                  bool
	// Tags are written in the description, because AWS only has tags for a group:
	// "description [a=1, b=2]". Together they have up to 512 characters.
	Tags map[string]string
	// KeepAfterCompletion leaves the schedule there after it runs, and its name in use.
	// By default AWS deletes it.
	KeepAfterCompletion bool
}

// ScheduleResult identifies a schedule.
type ScheduleResult struct {
	ScheduleName string
	ScheduleArn  string
}

// ScheduleInfo is what AWS knows of a schedule.
type ScheduleInfo struct {
	Name         string
	Arn          string
	State        string // "ENABLED" or "DISABLED"
	GroupName    string
	ScheduleTime time.Time // in its time zone; zero if it is not one of a single run
}

// schedule is a ScheduleConfig as AWS wants it.
type schedule struct {
	name, group, description, expression, timezone string

	window     *types.FlexibleTimeWindow
	target     *types.Target
	state      types.ScheduleState
	completion types.ActionAfterCompletion
}

var validName = regexp.MustCompile(`^[0-9a-zA-Z_.-]{1,64}$`)

func (c ScheduleConfig) build(roleArn string) (*schedule, error) {
	out := &schedule{
		name: c.Name, group: orDefault(c.GroupName, DefaultGroupName), timezone: orDefault(c.Timezone, DefaultTimezone),
		description: c.describe(), window: &types.FlexibleTimeWindow{Mode: types.FlexibleTimeWindowModeOff},
		state: types.ScheduleStateEnabled, completion: types.ActionAfterCompletionDelete,
	}
	zone, err := time.LoadLocation(out.timezone)
	switch {
	case !validName.MatchString(c.Name):
		return nil, errors.New(`scheduler: the name must have from 1 to 64 letters, digits, "-", "_" or "."`)
	case err != nil:
		return nil, fmt.Errorf("scheduler: unknown time zone %q", c.Timezone)
	case c.ScheduleTime.IsZero():
		return nil, errors.New("scheduler: the time is required")
	case c.ScheduleTime.Before(time.Now()):
		return nil, fmt.Errorf("scheduler: %s is in the past", c.ScheduleTime.Format(time.RFC3339))
	case utf8.RuneCountInString(out.description) > maxDescription:
		return nil, fmt.Errorf("scheduler: the description and the tags have more than %d characters", maxDescription)
	case c.FlexibleTimeWindowMinutes < 0 || c.FlexibleTimeWindowMinutes > 1440:
		return nil, errors.New("scheduler: the flexible window goes from 0 to 1440 minutes")
	case c.Target == nil || reflect.ValueOf(c.Target).Kind() == reflect.Pointer && reflect.ValueOf(c.Target).IsNil():
		return nil, errors.New("scheduler: the target is required")
	}
	// The hour is the one of its time zone, not that of UTC.
	out.expression = c.ScheduleTime.In(zone).Format(timeLayout)
	if c.FlexibleTimeWindowMinutes > 0 {
		out.window = &types.FlexibleTimeWindow{
			Mode: types.FlexibleTimeWindowModeFlexible, MaximumWindowInMinutes: aws.Int32(int32(c.FlexibleTimeWindowMinutes)),
		}
	}
	if c.Disabled {
		out.state = types.ScheduleStateDisabled
	}
	if c.KeepAfterCompletion {
		out.completion = types.ActionAfterCompletionNone
	}
	out.target, err = c.Target.target(roleArn)
	return out, err
}

func (c ScheduleConfig) describe() string {
	if len(c.Tags) == 0 {
		return c.Description
	}
	pairs := make([]string, 0, len(c.Tags))
	for _, key := range slices.Sorted(maps.Keys(c.Tags)) {
		pairs = append(pairs, key+"="+c.Tags[key])
	}
	return strings.TrimSpace(c.Description + " [" + strings.Join(pairs, ", ") + "]")
}

func orDefault(s, def string) string {
	if s == "" {
		return def
	}
	return s
}

func (s *schedule) create() *awsscheduler.CreateScheduleInput {
	return &awsscheduler.CreateScheduleInput{
		Name: &s.name, GroupName: &s.group, Description: &s.description, ScheduleExpression: &s.expression,
		ScheduleExpressionTimezone: &s.timezone, FlexibleTimeWindow: s.window, Target: s.target, State: s.state,
		ActionAfterCompletion: s.completion,
	}
}

func (s *schedule) update() *awsscheduler.UpdateScheduleInput {
	return &awsscheduler.UpdateScheduleInput{
		Name: &s.name, GroupName: &s.group, Description: &s.description, ScheduleExpression: &s.expression,
		ScheduleExpressionTimezone: &s.timezone, FlexibleTimeWindow: s.window, Target: s.target, State: s.state,
		ActionAfterCompletion: s.completion,
	}
}

func (s *Scheduler) do(ctx context.Context, operation, name, group string, attrs []attribute.KeyValue, fn func(ctx context.Context, group string) error) error {
	group = orDefault(group, DefaultGroupName)
	call := awsclient.Call{Step: "scheduler." + operation, Kind: trace.SpanKindClient, Attrs: attrs}
	call.Add(attribute.String("schedule.name", name), attribute.String("schedule.group", group))
	return s.calls.Do(ctx, call, func(ctx context.Context, _ *awsclient.Call) error {
		if name == "" {
			return errors.New("scheduler: the name is required")
		}
		return fn(ctx, group)
	})
}

func (s *Scheduler) save(ctx context.Context, operation string, cfg ScheduleConfig, send func(ctx context.Context, in *schedule) (*string, error)) (*ScheduleResult, error) {
	var out *ScheduleResult
	at := attribute.String("schedule.time", cfg.ScheduleTime.Format(time.RFC3339))
	err := s.do(ctx, operation, cfg.Name, cfg.GroupName, []attribute.KeyValue{at}, func(ctx context.Context, _ string) error {
		in, err := cfg.build(s.roleArn)
		if err != nil {
			return err
		}
		arn, err := send(ctx, in)
		if err != nil {
			return translate(operation, err)
		}
		out = &ScheduleResult{ScheduleName: cfg.Name, ScheduleArn: aws.ToString(arn)}
		return nil
	})
	return out, err
}

// CreateSchedule creates a schedule, or returns ErrAlreadyExists.
func (s *Scheduler) CreateSchedule(ctx context.Context, cfg ScheduleConfig) (*ScheduleResult, error) {
	return s.save(ctx, "create", cfg, func(ctx context.Context, in *schedule) (*string, error) {
		out, err := s.client.CreateSchedule(ctx, in.create())
		if err != nil {
			return nil, err
		}
		return out.ScheduleArn, nil
	})
}

// UpdateSchedule replaces a schedule with cfg: also what is empty. One that was disabled
// is enabled unless cfg says otherwise.
func (s *Scheduler) UpdateSchedule(ctx context.Context, cfg ScheduleConfig) (*ScheduleResult, error) {
	return s.save(ctx, "update", cfg, func(ctx context.Context, in *schedule) (*string, error) {
		out, err := s.client.UpdateSchedule(ctx, in.update())
		if err != nil {
			return nil, err
		}
		return out.ScheduleArn, nil
	})
}

// DeleteSchedule removes a schedule, or returns ErrNotFound. An empty groupName is
// DefaultGroupName.
func (s *Scheduler) DeleteSchedule(ctx context.Context, name, groupName string) error {
	return s.do(ctx, "delete", name, groupName, nil, func(ctx context.Context, group string) error {
		if _, err := s.client.DeleteSchedule(ctx, &awsscheduler.DeleteScheduleInput{Name: &name, GroupName: &group}); err != nil {
			return translate("delete", err)
		}
		return nil
	})
}

// GetSchedule reads a schedule, or returns ErrNotFound. An empty groupName is
// DefaultGroupName.
func (s *Scheduler) GetSchedule(ctx context.Context, name, groupName string) (*ScheduleInfo, error) {
	var out *ScheduleInfo
	err := s.do(ctx, "get", name, groupName, nil, func(ctx context.Context, group string) error {
		o, err := s.client.GetSchedule(ctx, &awsscheduler.GetScheduleInput{Name: &name, GroupName: &group})
		if err != nil {
			return translate("get", err)
		}
		out = &ScheduleInfo{Name: aws.ToString(o.Name), Arn: aws.ToString(o.Arn), State: string(o.State), GroupName: aws.ToString(o.GroupName)}
		// One made elsewhere may repeat, and then it has no single time.
		if zone, err := time.LoadLocation(orDefault(aws.ToString(o.ScheduleExpressionTimezone), DefaultTimezone)); err == nil {
			out.ScheduleTime, _ = time.ParseInLocation(timeLayout, aws.ToString(o.ScheduleExpression), zone)
		}
		return nil
	})
	return out, err
}
