package app

import (
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func withProxyGatewayState(t *testing.T, proxies []Proxy, runtime RuntimeConfig) {
	t.Helper()

	rtMu.Lock()
	oldRuntime := rtVal
	rtVal = runtime
	rtMu.Unlock()

	proxyMu.Lock()
	oldProxies := proxyCache
	proxyCache = append([]Proxy(nil), proxies...)
	proxyMu.Unlock()
	oldCursor := atomic.LoadUint64(&proxyCursor)
	atomic.StoreUint64(&proxyCursor, 0)

	slotsMu.Lock()
	oldSlots := slots
	slots = map[int64]*ipSlot{}
	slotsMu.Unlock()

	t.Cleanup(func() {
		rtMu.Lock()
		rtVal = oldRuntime
		rtMu.Unlock()

		proxyMu.Lock()
		proxyCache = oldProxies
		proxyMu.Unlock()
		atomic.StoreUint64(&proxyCursor, oldCursor)

		slotsMu.Lock()
		slots = oldSlots
		slotsMu.Unlock()
	})
}

func gatewayTestRuntime() RuntimeConfig {
	c := defaultConfig()
	return RuntimeConfig{
		RetryAttempts:         c.RetryAttempts,
		RetryDelaySec:         c.RetryDelaySec,
		RequestTimeout:        c.RequestTimeout,
		DefaultModel:          c.DefaultModel,
		PerIPConcurrent:       c.PerIPConcurrent,
		PerIPRPM:              c.PerIPRPM,
		PerIPRPH:              c.PerIPRPH,
		RetentionDays:         c.RetentionDays,
		LogRequests:           c.LogRequests,
		Impersonate:           c.Impersonate,
		GeminiBL:              c.GeminiBL,
		ProxyCooldownMin:      c.ProxyCooldownMin,
		FallbackDirect:        c.FallbackDirect,
		FallbackAnon:          c.FallbackAnon,
		GeminiBLAuto:          c.GeminiBLAuto,
		MaxPromptBytes:        c.MaxPromptBytes,
		ProxyGatewayMode:      c.ProxyGatewayMode,
		ProxyDisableKeepalive: c.ProxyDisableKeepalive,
	}
}

func TestAcquireSlotDefaultModeStillEnforcesProxyRPH(t *testing.T) {
	runtime := gatewayTestRuntime()
	runtime.ProxyGatewayMode = false
	runtime.PerIPConcurrent = 0
	runtime.PerIPRPM = 0
	runtime.PerIPRPH = 1
	proxy := Proxy{ID: 101, Name: "ordinary", URL: "http://proxy.invalid", Enabled: true}
	withProxyGatewayState(t, []Proxy{proxy}, runtime)

	picked, acquired, err := acquireSlot(0)
	if err != nil || !acquired || picked.ID != proxy.ID {
		t.Fatalf("first acquire = (%d, %v, %v), want proxy %d acquired", picked.ID, acquired, err, proxy.ID)
	}
	defer releaseSlot(picked.ID, acquired)

	_, acquired, err = acquireSlot(0)
	if err == nil || acquired {
		t.Fatalf("second acquire = (acquired=%v, err=%v), want RPH rejection", acquired, err)
	}
	rle, ok := err.(*RateLimitError)
	if !ok || rle.Reason != "rph" {
		t.Fatalf("second acquire error = %#v, want RateLimitError reason rph", err)
	}
}

func TestAcquireSlotGatewayModeBypassesProxyRPHAndCounters(t *testing.T) {
	runtime := gatewayTestRuntime()
	runtime.ProxyGatewayMode = true
	runtime.PerIPConcurrent = 1
	runtime.PerIPRPM = 1
	runtime.PerIPRPH = 1
	proxy := Proxy{ID: 102, Name: "gateway", URL: "http://gateway.invalid", Enabled: true}
	withProxyGatewayState(t, []Proxy{proxy}, runtime)

	s := getSlot(proxy.ID)
	s.hourWin = []int64{time.Now().Unix()}
	s.minuteWin = []int64{time.Now().Unix()}
	s.inflight = 1
	before := slotUsage(proxy.ID)

	picked, acquired, err := acquireSlot(0)
	if err != nil || acquired || picked.ID != proxy.ID {
		t.Fatalf("gateway acquire = (%d, %v, %v), want proxy %d without local slot", picked.ID, acquired, err, proxy.ID)
	}
	afterAcquire := slotUsage(proxy.ID)
	if afterAcquire != before {
		t.Fatalf("gateway acquire changed slot usage: before=%+v after=%+v", before, afterAcquire)
	}

	releaseSlot(picked.ID, acquired)
	afterRelease := slotUsage(proxy.ID)
	if afterRelease != before {
		t.Fatalf("gateway release changed unacquired slot: before=%+v after=%+v", before, afterRelease)
	}
}

func TestAcquireSlotGatewayModeStillRequiresHealthyProxy(t *testing.T) {
	runtime := gatewayTestRuntime()
	runtime.ProxyGatewayMode = true
	runtime.ProxyCooldownMin = 120
	runtime.FallbackDirect = false
	now := time.Now().Unix()

	for _, tc := range []struct {
		name  string
		proxy Proxy
	}{
		{"disabled", Proxy{ID: 103, Enabled: false}},
		{"cooling-down", Proxy{ID: 104, Enabled: true, FailCount: proxyFailThreshold, LastUsed: now}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			withProxyGatewayState(t, []Proxy{tc.proxy}, runtime)
			_, acquired, err := acquireSlot(tc.proxy.ID)
			if err == nil || acquired {
				t.Fatalf("acquire = (acquired=%v, err=%v), want unavailable", acquired, err)
			}
			if !strings.Contains(err.Error(), "all proxy slots unavailable") {
				t.Fatalf("error = %q, want unavailable proxy message", err)
			}
		})
	}
}

func TestAcquireSlotGatewayModePrefersBoundProxyAndFallsBack(t *testing.T) {
	runtime := gatewayTestRuntime()
	runtime.ProxyGatewayMode = true
	proxies := []Proxy{
		{ID: 105, Name: "fallback", Enabled: true},
		{ID: 106, Name: "preferred", Enabled: true},
	}
	withProxyGatewayState(t, proxies, runtime)

	picked, acquired, err := acquireSlot(106)
	if err != nil || acquired || picked.ID != 106 {
		t.Fatalf("preferred acquire = (%d, %v, %v), want proxy 106 without slot", picked.ID, acquired, err)
	}

	proxyMu.Lock()
	proxyCache[1].Enabled = false
	proxyMu.Unlock()
	picked, acquired, err = acquireSlot(106)
	if err != nil || acquired || picked.ID != 105 {
		t.Fatalf("fallback acquire = (%d, %v, %v), want proxy 105 without slot", picked.ID, acquired, err)
	}
}
