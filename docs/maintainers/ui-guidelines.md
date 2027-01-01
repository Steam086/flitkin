# Desktop interaction and flicker tests

Read this before changing [desktop UI](../../desktop/internal/gui). MyGo can process input in pass 0 and rebuild the same frame in pass 1. A stale binding can reverse a switch before the first visible frame.

## Design rules

1. Reserve visible disabling for persistent business conditions. For short local IPC (under 150 ms), use `.Disabled(busy).DimDisabled(false)` when guarding against repeated input. Preserve color, shadow and text. Never flash 0.5 opacity, a gray background or a temporary lock message. Keep unrelated controls active. Centralize this behavior in shared control styles.
2. Update the authoritative display value, list item and open dialog optimistically in the input pass. Serialize writes per device and field, coalescing rapid changes to the latest value. Keep independent settings responsive. On failure without a newer write, restore the last acknowledged value and report the error.
3. Increment the write generation for device changes. Capture it **before** `Snapshot()`. A stale result may update telemetry, but must preserve current configuration in both the list and dialog. Reapply pending field values even when applying a snapshot directly.
4. Keep old content during refresh. Swap when ready. For cold switches and multiple asynchronous results, hold the previous view for a 100 ms handoff with silent input blocking. Allow 100–150 ms before showing a slow-operation indicator. Use `c.Now()` and `c.After(...)` for frame timing.
5. Reserve fixed slots for status, timers, placeholders and actions. When changing theme call `c.DisableAnimations()` so foreground and background change together.

## Required regression coverage

For asynchronous writes, state changes, background refresh or dialog handoff, inject a controllably delayed `taskRunner`. The default synchronous `fileTask` in `ui.NewTester` skips in-flight frames.

- Inspect the click frame and a pending frame after `v.Advance(16ms)`. The new value must remain stable. Assert unrelated sibling regions are byte-identical with `bytes.Equal` and no lock message appears.
- Inject a snapshot captured before the write, both during the write and after completion. Neither may revert displayed configuration.
- Exercise repeated clicks and concurrent independent fields. Assert the daemon and UI converge on the latest value.
- Simulate a failed write and verify rollback, error feedback and preservation of newer pending values.
- Check fixed geometry and stale pixels across light, dark and reduced-motion scenarios.
