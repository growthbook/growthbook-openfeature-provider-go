// Package growthbook provides an OpenFeature provider implementation for the GrowthBook feature flagging system.
package growthbook

import (
	"context"
	"errors"
	"fmt"
	"math"
	"sync"
	"time"

	gb "github.com/growthbook/growthbook-golang"
	"github.com/open-feature/go-sdk/openfeature"
)

// defaultTimeout is how long Init waits for the initial feature load.
const defaultTimeout = 30 * time.Second

// Provider implements the OpenFeature provider interface for GrowthBook.
type Provider struct {
	gbClient       *gb.Client
	state          openfeature.State
	stateMutex     sync.RWMutex
	timeout        time.Duration // Timeout for feature loading
	usesDataSource bool          // Whether the client uses a built-in data source
	configErr      error         // Deferred construction error, surfaced from Init
}

// Metadata returns metadata about the provider.
func (p *Provider) Metadata() openfeature.Metadata {
	return openfeature.Metadata{
		Name: "GrowthBook Provider",
	}
}

// NewProvider creates a new instance of the GrowthBook OpenFeature provider.
//
// Configure it with the Option functions:
//
//	provider := growthbook.NewProvider(client,
//	    growthbook.WithTimeout(5*time.Second),
//	    growthbook.WithDataSource(false),
//	)
//
// Bare time.Duration and bool arguments are still accepted for backwards
// compatibility; see applyOptions.
//
// If gbClient is nil the error is deferred rather than reported here, because
// this constructor cannot return one: Init will fail with a clear message.
func NewProvider(gbClient *gb.Client, options ...interface{}) *Provider {
	cfg := applyOptions(options)

	var configErr error
	if gbClient == nil {
		configErr = errors.New("no GrowthBook client provided: pass a client built with gb.NewClient")
	}

	return &Provider{
		gbClient:       gbClient,
		state:          openfeature.NotReadyState,
		timeout:        cfg.timeout,
		usesDataSource: cfg.usesDataSource,
		configErr:      configErr,
	}
}

// Hooks returns any hooks the provider wishes to register.
func (p *Provider) Hooks() []openfeature.Hook {
	return []openfeature.Hook{}
}

// Init initializes the provider.
//
// The evaluation context argument is deliberately unused. The OpenFeature Go
// SDK merges the global, transaction, client and invocation contexts before
// every evaluation and hands the provider the result, so applying the global
// context here as well would only duplicate it.
func (p *Provider) Init(_ openfeature.EvaluationContext) error {
	p.setState(openfeature.NotReadyState)

	if p.configErr != nil {
		p.setState(openfeature.ErrorState)
		return &openfeature.ProviderInitError{
			// Fatal: a provider constructed without a client can never recover.
			ErrorCode: openfeature.ProviderFatalCode,
			Message:   p.configErr.Error(),
		}
	}

	// Only check for feature loading if a data source is being used.
	//
	// The state mutex is deliberately not held across this call: SetProvider
	// initializes asynchronously, and holding the lock through a network fetch
	// of up to p.timeout would park every concurrent evaluation on Status()
	// instead of letting it fail fast with PROVIDER_NOT_READY.
	if p.usesDataSource {
		// Create a context with a reasonable timeout for loading features
		ctx, cancel := context.WithTimeout(context.Background(), p.timeout)
		defer cancel()

		// If the client has a data source, ensure it's loaded
		if err := p.gbClient.EnsureLoaded(ctx); err != nil {
			p.setState(openfeature.ErrorState)
			return &openfeature.ProviderInitError{
				// Not fatal: a transient fetch failure at startup is
				// recoverable, and the caller of SetProviderAndWait can retry
				// registration. Fatal would tell the SDK never to use the
				// provider again.
				ErrorCode: openfeature.GeneralCode,
				Message:   fmt.Sprintf("failed to load GrowthBook features: %v", err),
			}
		}
	}

	// Mark as ready
	p.setState(openfeature.ReadyState)
	return nil
}

func (p *Provider) setState(state openfeature.State) {
	p.stateMutex.Lock()
	defer p.stateMutex.Unlock()
	p.state = state
}

// Status returns the current provider status
func (p *Provider) Status() openfeature.State {
	p.stateMutex.RLock()
	defer p.stateMutex.RUnlock()
	return p.state
}

// Shutdown cleans up any resources used by the provider
func (p *Provider) Shutdown() {
	p.stateMutex.Lock()
	defer p.stateMutex.Unlock()

	// Close the GrowthBook client to clean up resources
	if p.gbClient != nil {
		p.gbClient.Close()
	}

	// Set state to not ready on shutdown
	p.state = openfeature.NotReadyState
}

// resolve runs the shared evaluation pipeline: readiness check, GrowthBook
// evaluation, missing-flag handling, then conversion of the raw value to the
// requested type. Each typed *Evaluation method differs only in that final
// conversion, which is why it is the single parameter here.
//
// convert reports whether the GrowthBook value is usable as T. Returning false
// produces a type mismatch rather than a coerced value.
func resolve[T any](
	p *Provider,
	ctx context.Context,
	flag string,
	defaultValue T,
	evalCtx openfeature.FlattenedContext,
	typeName string,
	convert func(interface{}) (T, bool),
) (T, openfeature.ProviderResolutionDetail) {
	if p.Status() != openfeature.ReadyState {
		return defaultValue, openfeature.ProviderResolutionDetail{
			ResolutionError: openfeature.NewProviderNotReadyResolutionError("GrowthBook provider is not ready"),
			Reason:          openfeature.ErrorReason,
		}
	}

	feature, err := p.evaluateFlag(ctx, flag, evalCtx)
	if err != nil {
		return defaultValue, openfeature.ProviderResolutionDetail{
			ResolutionError: openfeature.NewGeneralResolutionError(err.Error()),
			Reason:          openfeature.ErrorReason,
		}
	}

	if feature == nil || feature.Source == gb.UnknownFeatureResultSource {
		return defaultValue, openfeature.ProviderResolutionDetail{
			ResolutionError: openfeature.NewFlagNotFoundResolutionError(fmt.Sprintf("flag '%s' not found", flag)),
			Reason:          openfeature.ErrorReason,
		}
	}

	// A cyclic prerequisite carries a nil value, so it has to be recognised
	// before the nil-value shortcut below or it degrades into a silent DEFAULT.
	if feature.Source == gb.CyclicPrerequisiteResultSource {
		return defaultValue, openfeature.ProviderResolutionDetail{
			ResolutionError: openfeature.NewParseErrorResolutionError(
				fmt.Sprintf("flag '%s' has a cyclic prerequisite chain", flag)),
			Reason: openfeature.ErrorReason,
		}
	}

	if feature.Value == nil {
		return defaultValue, createDefaultResolutionDetail()
	}

	value, ok := convert(feature.Value)
	if !ok {
		return defaultValue, openfeature.ProviderResolutionDetail{
			ResolutionError: openfeature.NewTypeMismatchResolutionError(
				fmt.Sprintf("flag '%s' exists but is not %s", flag, typeName)),
			Reason: openfeature.ErrorReason,
		}
	}

	return value, createResolutionDetail(feature)
}

// BooleanEvaluation evaluates a boolean feature flag.
func (p *Provider) BooleanEvaluation(ctx context.Context, flag string, defaultValue bool, evalCtx openfeature.FlattenedContext) openfeature.BoolResolutionDetail {
	value, detail := resolve(p, ctx, flag, defaultValue, evalCtx, "a boolean value", asBool)
	return openfeature.BoolResolutionDetail{Value: value, ProviderResolutionDetail: detail}
}

// StringEvaluation evaluates a string feature flag.
func (p *Provider) StringEvaluation(ctx context.Context, flag string, defaultValue string, evalCtx openfeature.FlattenedContext) openfeature.StringResolutionDetail {
	value, detail := resolve(p, ctx, flag, defaultValue, evalCtx, "a string value", asString)
	return openfeature.StringResolutionDetail{Value: value, ProviderResolutionDetail: detail}
}

// FloatEvaluation evaluates a float feature flag.
func (p *Provider) FloatEvaluation(ctx context.Context, flag string, defaultValue float64, evalCtx openfeature.FlattenedContext) openfeature.FloatResolutionDetail {
	value, detail := resolve(p, ctx, flag, defaultValue, evalCtx, "a numeric value", asFloat)
	return openfeature.FloatResolutionDetail{Value: value, ProviderResolutionDetail: detail}
}

// IntEvaluation evaluates an integer feature flag.
func (p *Provider) IntEvaluation(ctx context.Context, flag string, defaultValue int64, evalCtx openfeature.FlattenedContext) openfeature.IntResolutionDetail {
	value, detail := resolve(p, ctx, flag, defaultValue, evalCtx, "an integer value", asInt)
	return openfeature.IntResolutionDetail{Value: value, ProviderResolutionDetail: detail}
}

// ObjectEvaluation evaluates an object feature flag.
func (p *Provider) ObjectEvaluation(ctx context.Context, flag string, defaultValue interface{}, evalCtx openfeature.FlattenedContext) openfeature.InterfaceResolutionDetail {
	value, detail := resolve(p, ctx, flag, defaultValue, evalCtx, "an object value", asInterface)
	return openfeature.InterfaceResolutionDetail{Value: value, ProviderResolutionDetail: detail}
}

func asBool(v interface{}) (bool, bool) {
	b, ok := v.(bool)
	return b, ok
}

func asString(v interface{}) (string, bool) {
	s, ok := v.(string)
	return s, ok
}

// asFloat widens the numeric kinds GrowthBook can produce. JSON numbers decode
// to float64, so that is the common case; the integer kinds are accepted
// because widening them is lossless.
func asFloat(v interface{}) (float64, bool) {
	switch n := v.(type) {
	case float64:
		return n, true
	case float32:
		return float64(n), true
	case int:
		return float64(n), true
	case int64:
		return float64(n), true
	default:
		return 0, false
	}
}

// asInt accepts integer kinds, and floats only when they carry no fractional
// part. JSON has a single number type, so an integer flag arrives as float64
// and must be accepted; 3.9 must not, because silently truncating it to 3
// returns a value the flag was never set to.
func asInt(v interface{}) (int64, bool) {
	switch n := v.(type) {
	case int64:
		return n, true
	case int:
		return int64(n), true
	case float64:
		if n != math.Trunc(n) || n > math.MaxInt64 || n < math.MinInt64 {
			return 0, false
		}
		return int64(n), true
	case float32:
		return asInt(float64(n))
	default:
		return 0, false
	}
}

func asInterface(v interface{}) (interface{}, bool) {
	return v, true
}

// evaluateFlag calls GrowthBook's feature evaluation
func (p *Provider) evaluateFlag(ctx context.Context, flag string, evalCtx openfeature.FlattenedContext) (*gb.FeatureResult, error) {
	// WithAttributeOverrides returns a child client rather than mutating this
	// one, so the result has to be used. It also reports an error, which would
	// otherwise leave a nil client to dereference below.
	//
	// Overrides, not WithAttributes: the evaluation context is layered on top
	// of attributes configured on the client itself, so rules that depend on
	// client-level attributes keep matching. WithAttributes would replace the
	// whole set.
	client, err := p.gbClient.WithAttributeOverrides(toAttributes(evalCtx))
	if err != nil {
		return nil, fmt.Errorf("failed to apply evaluation context: %w", err)
	}

	return client.EvalFeature(ctx, flag), nil
}

// createResolutionDetail creates a ProviderResolutionDetail from a GrowthBook feature result
func createResolutionDetail(feature *gb.FeatureResult) openfeature.ProviderResolutionDetail {
	metadata := openfeature.FlagMetadata{
		"source":     string(feature.Source),
		"experiment": feature.InExperiment(),
	}
	// The rule that produced the value, when one did. For experiments the
	// variant carries the variation, so this is the only place the rule id
	// surfaces; it is also what lets consumers disambiguate the lossy "force"
	// source. Matches the JS providers' flagMetadata.ruleId.
	if feature.RuleId != "" {
		metadata["ruleId"] = feature.RuleId
	}

	return openfeature.ProviderResolutionDetail{
		Reason:       reasonFor(feature),
		Variant:      variantFor(feature),
		FlagMetadata: metadata,
	}
}

// reasonFor maps GrowthBook's evaluation source onto an OpenFeature reason.
//
// Every source that was not "unknownFeature" or "defaultValue" used to collapse
// into TARGETING_MATCH, which reported experiments as targeting matches and
// left SPLIT unused.
func reasonFor(feature *gb.FeatureResult) openfeature.Reason {
	switch feature.Source {
	case gb.ExperimentResultSource:
		return openfeature.SplitReason
	case gb.ForceResultSource:
		// Lossy by necessity: GrowthBook reports "force" for forced rules
		// whether or not the rule had conditions or rollout coverage, and the
		// FeatureResult does not carry the rule definition. Consumers needing
		// the distinction can read flagMetadata["source"] and the rule id.
		return openfeature.TargetingMatchReason
	case gb.OverrideResultSource:
		// Overrides are programmatic forces, not user targeting.
		return openfeature.StaticReason
	case gb.PrerequisiteResultSource:
		// A prerequisite-blocked feature returns nil and falls back to the
		// caller's default, which is a DEFAULT outcome, not a targeting match.
		return openfeature.DefaultReason
	case gb.DefaultValueResultSource:
		return openfeature.DefaultReason
	case gb.UnknownFeatureResultSource, gb.CyclicPrerequisiteResultSource:
		return openfeature.ErrorReason
	default:
		return openfeature.UnknownReason
	}
}

// variantFor identifies which value the user received. For an experiment that
// is the assigned variation, not the rule that started it; the rule id is the
// best available identifier for everything else.
func variantFor(feature *gb.FeatureResult) string {
	if feature.ExperimentResult != nil {
		if key := feature.ExperimentResult.Key; key != "" {
			return key
		}
		return fmt.Sprintf("%d", feature.ExperimentResult.VariationId)
	}
	return feature.RuleId
}

// createDefaultResolutionDetail creates a default ProviderResolutionDetail
func createDefaultResolutionDetail() openfeature.ProviderResolutionDetail {
	return openfeature.ProviderResolutionDetail{
		Reason: openfeature.DefaultReason,
	}
}

// GetClient returns the underlying GrowthBook client
func (p *Provider) GetClient() *gb.Client {
	return p.gbClient
}
