package pricing

// mediaBuiltinAsOf records when the built-in generation prices below were
// last reviewed.
//
// The same caveat as the token table applies, and more strongly: generation
// prices change often and differ per channel and per resolution. These
// entries are a starting point so a fresh install reports a real number
// instead of 「未定价」, and every one of them can be overridden through a
// media price file.
const mediaBuiltinAsOf = "2025-01"

// loadBuiltin installs the built-in generation price table.
//
// Amounts are USD. Images are priced per produced item; videos are priced
// per second of output, because that is how the vendors bill them.
//
// A model with no entry is treated as UNKNOWN PRICE, never as free, so a
// missing entry surfaces as a gap to fix rather than as zero spend.
func (t *MediaTable) loadBuiltin() {
	t.mu.Lock()
	t.asOf = mediaBuiltinAsOf
	t.mu.Unlock()

	entries := map[string]MediaRates{
		// ---- ByteDance / 即梦 ----
		"image:seedream-3.0":   {PerItem: 0.02},
		"image:seedream-3.0-*": {PerItem: 0.02},
		"image:seedream-4.0":   {PerItem: 0.03},
		"image:seedream-4.0-*": {PerItem: 0.03},
		"image:seedream-4.5":   {PerItem: 0.04},
		"image:seedream-4.5-*": {PerItem: 0.04},

		// ---- OpenAI ----
		"image:gpt-image-1":   {PerItem: 0.042},
		"image:gpt-image-1-*": {PerItem: 0.042},
		"image:dall-e-3":      {PerItem: 0.04},
		"image:dall-e-3-*":    {PerItem: 0.04},

		// ---- Google ----
		"image:imagen-3":       {PerItem: 0.03},
		"image:imagen-3-*":     {PerItem: 0.03},
		"image:gemini-*-image": {PerItem: 0.067},
		"video:veo-3":          {PerSecond: 0.40},
		"video:veo-3-*":        {PerSecond: 0.40},
		"video:veo-3-fast":     {PerSecond: 0.10},
		"video:veo-3-fast-*":   {PerSecond: 0.10},

		// ---- 快手 / 可灵 ----
		"video:kling-v1":     {PerSecond: 0.03},
		"video:kling-v1-*":   {PerSecond: 0.03},
		"video:kling-v1.6":   {PerSecond: 0.04},
		"video:kling-v1.6-*": {PerSecond: 0.04},
		"video:kling-v2":     {PerSecond: 0.059},
		"video:kling-v2-*":   {PerSecond: 0.059},
		"video:kling-v2-0":   {PerSecond: 0.059},
		"video:kling-v2-0-*": {PerSecond: 0.059},
		"video:kling-v2-1":   {PerSecond: 0.07},
		"video:kling-v2-1-*": {PerSecond: 0.07},

		// ---- MiniMax ----
		"video:minimax-hailuo-02":   {PerSecond: 0.03},
		"video:minimax-hailuo-02-*": {PerSecond: 0.03},
		"video:minimax-video-01":    {PerSecond: 0.03},
		"video:minimax-video-01-*":  {PerSecond: 0.03},

		// ---- 阿里 / 通义万相 ----
		"image:wanx-v1":      {PerItem: 0.02},
		"image:wanx-v1-*":    {PerItem: 0.02},
		"video:wan2.1-t2v":   {PerSecond: 0.02},
		"video:wan2.1-t2v-*": {PerSecond: 0.02},

		// ---- Stability ----
		"image:stable-diffusion-xl":   {PerItem: 0.01},
		"image:stable-diffusion-xl-*": {PerItem: 0.01},
	}

	for key, rates := range entries {
		kind, model := splitMediaKey(key)
		if kind == "" || model == "" {
			continue
		}
		t.Set(kind, model, rates)
	}
}

// splitMediaKey splits a "kind:model" key.
func splitMediaKey(key string) (string, string) {
	for i := 0; i < len(key); i++ {
		if key[i] == ':' {
			return key[:i], key[i+1:]
		}
	}
	return "", ""
}
