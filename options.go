package growthbook

import "time"

// Option configures a Provider. Pass options to NewProvider:
//
//	provider := growthbook.NewProvider(client,
//	    growthbook.WithTimeout(5*time.Second),
//	    growthbook.WithDataSource(false),
//	)
type Option func(*providerConfig)

type providerConfig struct {
	timeout        time.Duration
	usesDataSource bool
}

// WithTimeout sets how long Init waits for the initial feature load.
// Values of zero or less are ignored, leaving the default of 30s.
func WithTimeout(timeout time.Duration) Option {
	return func(c *providerConfig) {
		if timeout > 0 {
			c.timeout = timeout
		}
	}
}

// WithDataSource declares whether the GrowthBook client loads features from a
// data source. When true (the default) Init blocks until features are loaded
// and fails if they cannot be. Set it to false for clients built from in-memory
// features, where there is nothing to wait for.
func WithDataSource(usesDataSource bool) Option {
	return func(c *providerConfig) {
		c.usesDataSource = usesDataSource
	}
}

// applyOptions builds the provider configuration from the variadic arguments.
//
// Options are accepted in two forms. The typed Option functions above are the
// supported API. Bare time.Duration and bool values are also honoured, because
// that is how options were passed before Option existed:
//
//	NewProvider(client, 5*time.Second, false)   // deprecated, still works
//
// Prefer the Option functions: they are checked at compile time and say what
// they mean at the call site, which a bare `false` does not.
func applyOptions(options []interface{}) providerConfig {
	cfg := providerConfig{
		timeout:        defaultTimeout,
		usesDataSource: true,
	}

	for _, option := range options {
		switch opt := option.(type) {
		case Option:
			opt(&cfg)
		case func(*providerConfig):
			opt(&cfg)
		case time.Duration:
			WithTimeout(opt)(&cfg)
		case bool:
			WithDataSource(opt)(&cfg)
		}
	}

	return cfg
}
