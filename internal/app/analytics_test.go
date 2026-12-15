package app

import (
	"context"
	"testing"

	"lever/internal/analytics"
	"lever/internal/model"
)

func TestClassifyAcceptedRunOrigins(t *testing.T) {
	mainSession := model.Session{Kind: "main"}
	topicSession := model.Session{Kind: "topic"}

	cases := []struct {
		name        string
		ctx         context.Context
		run         model.Run
		session     model.Session
		origin      sendOrigin
		wantTrigger analytics.Trigger
		wantSurface analytics.Surface
		wantFeature analytics.Feature
		wantMode    analytics.RunMode
		wantDeliv   analytics.Delivery
	}{
		{
			name:        "desktop topic steer",
			ctx:         WithAnalyticsSurface(context.Background(), analytics.SurfaceDesktop),
			run:         model.Run{Operation: "topic", Delivery: "steer"},
			session:     topicSession,
			wantTrigger: analytics.TriggerUser,
			wantSurface: analytics.SurfaceDesktop,
			wantFeature: analytics.FeatureChat,
			wantMode:    analytics.ModeTopic,
			wantDeliv:   analytics.DeliverySteer,
		},
		{
			name:        "cli main direct",
			ctx:         WithAnalyticsSurface(context.Background(), analytics.SurfaceCLI),
			run:         model.Run{Operation: "main"},
			session:     mainSession,
			wantTrigger: analytics.TriggerUser,
			wantSurface: analytics.SurfaceCLI,
			wantFeature: analytics.FeatureChat,
			wantMode:    analytics.ModeMain,
			wantDeliv:   analytics.DeliveryDirect,
		},
		{
			name:        "remote hub",
			ctx:         context.Background(),
			run:         model.Run{Operation: "topic", Delivery: "queue"},
			session:     topicSession,
			origin:      sendOrigin{remote: &remoteOrigin{scope: model.SharedScope{HubID: "hub-1", SpaceID: "space-1"}}},
			wantTrigger: analytics.TriggerUser,
			wantSurface: analytics.SurfaceRemoteCloud,
			wantFeature: analytics.FeatureChat,
			wantMode:    analytics.ModeTopic,
			wantDeliv:   analytics.DeliveryQueue,
		},
		{
			name:        "remote lan",
			ctx:         context.Background(),
			run:         model.Run{Operation: "main"},
			session:     mainSession,
			origin:      sendOrigin{remote: &remoteOrigin{scope: model.SharedScope{HubID: "dev-1", SpaceID: PeerCommandSpace}}},
			wantTrigger: analytics.TriggerUser,
			wantSurface: analytics.SurfaceRemoteLAN,
			wantFeature: analytics.FeatureChat,
			wantMode:    analytics.ModeMain,
			wantDeliv:   analytics.DeliveryDirect,
		},
		{
			name:        "automation excluded from user trigger",
			ctx:         context.Background(),
			run:         model.Run{AutomationID: "auto-1", Operation: "main", Delivery: "queue"},
			session:     mainSession,
			origin:      sendOrigin{automation: &automationFire{}},
			wantTrigger: analytics.TriggerAutomation,
			wantSurface: analytics.SurfaceAutomation,
			wantFeature: analytics.FeatureAutomation,
			wantMode:    analytics.ModeMain,
			wantDeliv:   analytics.DeliveryQueue,
		},
		{
			name:        "delegation child run",
			ctx:         context.Background(),
			run:         model.Run{LocalDelegation: true},
			session:     model.Session{Kind: "topic", ParentRunID: "parent-1"},
			origin:      sendOrigin{localDelegation: true},
			wantTrigger: analytics.TriggerDelegation,
			wantSurface: analytics.SurfaceDelegation,
			wantFeature: analytics.FeatureDelegation,
			wantMode:    analytics.ModeDelegation,
			wantDeliv:   analytics.DeliveryDirect,
		},
		{
			name:        "larkx personal channel",
			ctx:         context.Background(),
			run:         model.Run{Operation: "main"},
			session:     mainSession,
			origin:      sendOrigin{channel: &channelInput{}, personal: &personalTurn{}},
			wantTrigger: analytics.TriggerChannel,
			wantSurface: analytics.SurfaceLarkx,
			wantFeature: analytics.FeatureChannel,
			wantMode:    analytics.ModeMain,
			wantDeliv:   analytics.DeliveryDirect,
		},
		{
			name:        "auto retry",
			ctx:         context.Background(),
			run:         model.Run{Operation: "topic", AutoRetryCount: 1},
			session:     topicSession,
			origin:      sendOrigin{autoRetry: true, autoRetryCount: 1},
			wantTrigger: analytics.TriggerAutoRetry,
			wantSurface: analytics.SurfaceInternal,
			wantFeature: analytics.FeatureChat,
			wantMode:    analytics.ModeTopic,
			wantDeliv:   analytics.DeliveryDirect,
		},
		{
			name:        "idle compaction",
			ctx:         context.Background(),
			run:         model.Run{Operation: "main"},
			session:     mainSession,
			origin:      sendOrigin{idleCompaction: true},
			wantTrigger: analytics.TriggerCompaction,
			wantSurface: analytics.SurfaceInternal,
			wantFeature: analytics.FeatureChat,
			wantMode:    analytics.ModeMain,
			wantDeliv:   analytics.DeliveryDirect,
		},
		{
			name:        "task dispatch",
			ctx:         WithAnalyticsSurface(context.Background(), analytics.SurfaceWeb),
			run:         model.Run{Operation: "topic", Task: &model.RunTask{ID: "t1"}},
			session:     topicSession,
			wantTrigger: analytics.TriggerUser,
			wantSurface: analytics.SurfaceWeb,
			wantFeature: analytics.FeatureWorks,
			wantMode:    analytics.ModeTask,
			wantDeliv:   analytics.DeliveryDirect,
		},
		{
			name:        "comparison run",
			ctx:         WithAnalyticsSurface(context.Background(), analytics.SurfaceDesktop),
			run:         model.Run{Operation: "topic", ComparisonID: "cmp-1"},
			session:     topicSession,
			wantTrigger: analytics.TriggerUser,
			wantSurface: analytics.SurfaceDesktop,
			wantFeature: analytics.FeatureCompare,
			wantMode:    analytics.ModeCompare,
			wantDeliv:   analytics.DeliveryDirect,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := classifyAcceptedRun(tc.ctx, tc.run, tc.session, tc.origin)
			if got.trigger != tc.wantTrigger || got.surface != tc.wantSurface || got.feature != tc.wantFeature || got.mode != tc.wantMode || got.delivery != tc.wantDeliv {
				t.Fatalf("got %+v, want trigger=%s surface=%s feature=%s mode=%s delivery=%s",
					got, tc.wantTrigger, tc.wantSurface, tc.wantFeature, tc.wantMode, tc.wantDeliv)
			}
		})
	}
}
