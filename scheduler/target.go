package scheduler

import (
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/scheduler/types"
)

// ScheduleTarget is what a schedule calls: a LambdaTarget.
type ScheduleTarget interface {
	target(roleArn string) (*types.Target, error)
}

// LambdaTarget calls a Lambda function.
type LambdaTarget struct {
	LambdaArn   string
	Payload     any          // what the function receives, as JSON
	RetryPolicy *RetryPolicy // nil is 3 attempts in 1 hour
}

// RetryPolicy says what to do if the target fails.
type RetryPolicy struct {
	MaxAttempts     int32 // from 0, which does not try again, to 185
	MaxEventAgeSecs int32 // from 60 to 86400; 0 is 3600
}

func (t LambdaTarget) target(roleArn string) (*types.Target, error) {
	if t.LambdaArn == "" {
		return nil, errors.New("scheduler: the ARN of the lambda is required")
	}
	payload, err := json.Marshal(t.Payload)
	if err != nil {
		return nil, fmt.Errorf("scheduler: the payload is not valid JSON: %T", t.Payload)
	}
	policy := RetryPolicy{MaxAttempts: 3}
	if t.RetryPolicy != nil {
		policy = *t.RetryPolicy
	}
	if policy.MaxEventAgeSecs == 0 {
		policy.MaxEventAgeSecs = 3600
	}
	if policy.MaxAttempts < 0 || policy.MaxAttempts > 185 || policy.MaxEventAgeSecs < 60 || policy.MaxEventAgeSecs > 86400 {
		return nil, errors.New("scheduler: RetryPolicy goes from 0 to 185 attempts and from 60 to 86400 seconds")
	}
	return &types.Target{
		Arn: &t.LambdaArn, RoleArn: &roleArn, Input: aws.String(string(payload)),
		RetryPolicy: &types.RetryPolicy{MaximumRetryAttempts: &policy.MaxAttempts, MaximumEventAgeInSeconds: &policy.MaxEventAgeSecs},
	}, nil
}

// NewWebhookSchedule returns a schedule that makes an HTTP request through a Lambda
// function, which receives url, method, body and headers.
func NewWebhookSchedule(name, description, groupName string, scheduledTime time.Time, lambdaProxyArn, webhookURL, method string, payload any) ScheduleConfig {
	return ScheduleConfig{
		Name: name, Description: description, GroupName: groupName, ScheduleTime: scheduledTime,
		Target: &LambdaTarget{LambdaArn: lambdaProxyArn, Payload: map[string]any{
			"url": webhookURL, "method": method, "body": payload,
			"headers": map[string]string{"Content-Type": "application/json"},
		}},
	}
}
