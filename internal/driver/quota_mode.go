package driver

import (
	"time"

	"github.com/yambrouter/yambrouter/internal/model"
)

// QuotaModeFor resolves how a channel's allowance behaves.
//
// The resolution order is deliberate:
//
//  1. The plugin's declared mode, when it has one. A vendor whose terms leave
//     no choice states it once, and every channel of that type inherits it.
//  2. The channel's own choice, when the operator made one. A self-hosted
//     relay has no fixed terms, so the operator decides per deployment: the
//     same relay can be pay-as-you-go on one and unlimited on another.
//  3. Pay-as-you-go, which is what the gateway has always done: an upstream
//     that reports an exhausted allowance is believed, and the channel is
//     taken out of rotation until the operator acts.
//
// The third rule matters most. Treating an undeclared channel as unlimited
// would silently switch off the protection against repeatedly contacting a
// dead channel, so "unlimited" is something an operator has to choose
// deliberately, never something a channel gets by omission.
func QuotaModeFor(spec Spec, p *model.Provider) model.QuotaMode {
	if spec.QuotaMode != "" {
		return spec.QuotaMode
	}
	if p != nil && p.Meta != nil && p.Meta.QuotaMode != "" {
		if model.IsValidQuotaMode(p.Meta.QuotaMode) {
			return p.Meta.QuotaMode
		}
	}
	return model.QuotaModePayg
}

// QuotaModeForProvider resolves the allowance mode of a stored channel.
func QuotaModeForProvider(p *model.Provider) model.QuotaMode {
	if p == nil {
		return model.QuotaModeUnlimited
	}
	spec, ok := SpecFor(p.Driver)
	if !ok {
		spec = genericSpec()
	}
	return QuotaModeFor(spec, p)
}

// BlocksWhenDepleted reports whether an exhausted channel must stop being
// selected.
//
// A pay-as-you-go balance does not come back, so the channel stays out until
// the operator tops it up. A subscription plan is restored on its period, so
// the channel is skipped until then and becomes usable again by itself. An
// unlimited channel is never blocked: the gateway has no basis to judge it.
func BlocksWhenDepleted(mode model.QuotaMode) bool {
	switch mode {
	case model.QuotaModePayg, model.QuotaModePlan:
		return true
	default:
		return false
	}
}

// BlocksNow reports whether an exhausted channel must be skipped right now.
//
// For a plan the block expires with the period it belongs to: once the
// renewal time has passed the allowance is back, and a channel that is
// usable again must not stay out of rotation just because it was exhausted
// earlier in the period.
//
// The expiry time is deliberately not consulted here. It marks the end of the
// plan itself, not the end of a period, so passing it does not restore
// anything — the operator has to act.
func BlocksNow(quota *model.ProviderQuota, mode model.QuotaMode, now time.Time) bool {
	if quota == nil || !quota.IsDepleted {
		return false
	}
	if !BlocksWhenDepleted(mode) {
		return false
	}
	if (mode == model.QuotaModePlan || quota.WindowKind != "") && quota.ResetAt != nil && !quota.ResetAt.After(now) {
		return false
	}
	return true
}

// RetiresOnQuotaError reports whether an upstream "allowance exhausted" error
// should take the channel out of rotation.
//
// A plan whose period end is unknown is left alone: the gateway cannot tell
// when the allowance comes back, so retiring the channel would take a
// working one out of rotation indefinitely. Such a channel is instead handled
// by the circuit breaker, which cools down and retries. A plan whose period
// end is known is retired until that time, and BlocksNow lets it back in.
func RetiresOnQuotaError(mode model.QuotaMode, quota *model.ProviderQuota) bool {
	switch mode {
	case model.QuotaModePayg:
		return true
	case model.QuotaModePlan:
		// A plan retires only while its period is still running. Once the
		// period has elapsed the allowance is back, so an upstream error at
		// that moment says nothing about the allowance.
		return quota != nil && quota.ResetAt != nil && quota.ResetAt.After(time.Now())
	default:
		return false
	}
}
