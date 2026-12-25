# GrowthBook OpenFeature Provider for Go

This is an OpenFeature provider implementation for [GrowthBook](https://www.growthbook.io/), a feature flagging and A/B testing platform.

## Installation

```bash
go get github.com/growthbook/growthbook-openfeature-provider-go
```

Requires Go 1.22+ (unchanged).

> **Upgrading note:** this provider depends on `growthbook-golang` v0.9.0. If your application also uses `growthbook-golang` directly, note the changes since v0.2.x: `ExperimentCallback` takes a user-context parameter (v0.4.0), targeting conditions are strict about types and hashing matches the JavaScript SDK for non-ASCII ids (v0.7.0), and features API requests default to a 10s timeout, configurable with `WithRequestTimeout` (v0.9.0).

## Usage

### Basic Setup

```go
package main

import (
    "context"
    "fmt"
    "log"
    "time"

    gb "github.com/growthbook/growthbook-golang"
    gbprovider "github.com/growthbook/growthbook-openfeature-provider-go"
    "github.com/open-feature/go-sdk/openfeature"
)

func main() {
    // Create a GrowthBook client
    gbClient, err := gb.NewClient(context.Background(),
        gb.WithAPIHost("https://cdn.growthbook.io"),
        gb.WithClientKey("YOUR_CLIENT_KEY"),
    )
    if err != nil {
        log.Fatalf("Failed to create GrowthBook client: %v", err)
    }

    // Create the GrowthBook provider
    provider := gbprovider.NewProvider(gbClient,
        gbprovider.WithTimeout(5*time.Second),
    )

    // SetProviderAndWait blocks until the provider has loaded features.
    // openfeature.SetProvider initializes asynchronously, so flags evaluated
    // immediately afterwards can return PROVIDER_NOT_READY.
    err = openfeature.SetProviderAndWait(provider)
    if err != nil {
        log.Fatalf("Failed to set provider: %v", err)
    }
    defer provider.Shutdown()

    // Create an OpenFeature client
    client := openfeature.NewClient("example-app")

    // Create an evaluation context
    evalCtx := openfeature.NewEvaluationContext("user-123", map[string]interface{}{
        "email": "user@example.com",
        "country": "US",
    })

    // Evaluate flags
    boolValue, err := client.BooleanValue(context.Background(), "feature-flag-key", false, evalCtx)
    if err != nil {
        log.Printf("Error evaluating flag: %v", err)
    } else {
        fmt.Printf("Feature flag value: %v\n", boolValue)
    }
}
```

### Configuration

`NewProvider` takes option functions:

| Option | Default | Purpose |
| --- | --- | --- |
| `WithTimeout(d)` | 30s | How long `Init` waits for the initial feature load |
| `WithDataSource(b)` | `true` | Whether the client loads features from a data source. Set `false` for in-memory features, where there is nothing to wait for |

```go
provider := gbprovider.NewProvider(gbClient,
    gbprovider.WithTimeout(5*time.Second),
    gbprovider.WithDataSource(false),
)
```

Bare `time.Duration` and `bool` arguments — `NewProvider(client, 5*time.Second, false)` — are still accepted for backwards compatibility, but the option functions are checked at compile time and say what they mean at the call site.

### Evaluation context

GrowthBook buckets users on the `id` attribute. The provider maps OpenFeature's targeting key onto `id`, so a standard evaluation context works:

```go
evalCtx := openfeature.NewEvaluationContext("user-123", map[string]interface{}{
    "country": "US",
})
```

Setting an `id` attribute explicitly takes precedence over the targeting key. All attributes — including the targeting key under its own `targetingKey` name — pass through to GrowthBook unchanged, so existing rules that reference `targetingKey` directly keep matching.

The one exception is `time.Time` values: GrowthBook compares dates as strings, so they are sent as UTC ISO 8601 strings such as `2026-06-01T12:00:00.000Z`.

The evaluation context is layered over attributes configured on the GrowthBook client itself: client-level attributes stay visible to rules unless the context overrides them by name.

### Evaluation reasons

GrowthBook's evaluation source is mapped onto the standard OpenFeature reasons, with the raw source kept in flag metadata:

| GrowthBook source | Reason | Variant |
| --- | --- | --- |
| `experiment` | `SPLIT` | assigned variation |
| `force` | `TARGETING_MATCH` | rule id |
| `override` | `STATIC` | rule id |
| `prerequisite` (blocked) | `DEFAULT` | |
| `defaultValue` | `DEFAULT` | rule id, if any |
| `unknownFeature` | `ERROR` (`FLAG_NOT_FOUND`) | |
| `cyclicPrerequisite` | `ERROR` (`PARSE_ERROR`) | |

The `force` mapping is lossy by necessity: GrowthBook reports `force` for forced rules whether or not the rule carried conditions or rollout coverage, and the result does not include the rule definition. Consumers needing the distinction can read `flagMetadata["source"]` and the rule id.

Flag values are validated rather than coerced. An integer flag satisfies `FloatValue` because widening is lossless, but a fractional value such as `3.9` read through `IntValue` returns a type mismatch rather than silently truncating to `3`.

### Tracking

The provider implements OpenFeature's tracking API, forwarding events to GrowthBook's `LogEvent`. The evaluation context becomes the GrowthBook user context, so events are attributed to the same user your flags are bucketed for.

```go
details := openfeature.NewTrackingEventDetails(42).Add("sku", "abc-1")
client.Track(context.Background(), "purchase", evalCtx, details)
```

The numeric value is folded into the GrowthBook event properties under `value`. Events require an event logger or the GrowthBook tracking plugin on the client; without one GrowthBook logs a warning and drops them.

### Using In-Memory Feature Flags

You can also initialize the GrowthBook client with in-memory feature flags for testing:

```go
// Create a client with in-memory features
gbClient, _ := gb.NewClient(context.Background(),
    gb.WithAttributes(map[string]interface{}{
        "id": "user-123",
    }),
    gb.WithFeatures(map[string]interface{}{
        "my-feature": map[string]interface{}{
            "defaultValue": false,
            "rules": []map[string]interface{}{
                {
                    "condition": map[string]interface{}{
                        "id": "user-123",
                    },
                    "force": true,
                },
            },
        },
    }),
)

// When using in-memory features without a data source, specify false for usesDataSource
// This skips waiting for features to be loaded from a remote source
provider := gbprovider.NewProvider(gbClient, false)
```

The `NewProvider` function accepts two optional parameters:

1. `time.Duration`: Timeout for feature loading (default: 30 seconds)
2. `bool`: Indicates if the client uses a data source (default: true)

When specifying `usesDataSource` as `false`, the provider won't try to wait for features to load, which is useful for:

- Test environments
- In-memory feature flag usage
- Avoiding timeouts when no data source is configured

### Getting Feature Value Details

To get more information about flag evaluation:

```go
valueDetails, err := client.BooleanValueDetails(context.Background(), "feature-flag-key", false, evalCtx)
if err != nil {
    log.Printf("Error evaluating flag: %v", err)
} else {
    fmt.Printf("Value: %v\n", valueDetails.Value)
    fmt.Printf("Reason: %s\n", valueDetails.Reason)
    fmt.Printf("Variant: %s\n", valueDetails.Variant)
}
```

### Error Handling

The provider handles various error conditions gracefully:

- **Nil Client**: If a nil GrowthBook client is provided, the provider will enter an error state and return appropriate errors for all operations.
- **Timeout Errors**: For clients with data sources, the provider will wait up to the specified timeout for features to load.
- **Type Mismatches**: If a flag exists but has the wrong type, the provider returns the default value and an appropriate error.
- **Missing Flags**: If a flag doesn't exist, the provider returns the default value and a flag-not-found error.

## Features

This provider supports:

- Boolean, string, number (float/int), and object flag types
- Evaluation contexts for targeting and segmentation
- Flag metadata
- Experiment tracking
- Remote feature configurations via GrowthBook SDK

## License

MIT
