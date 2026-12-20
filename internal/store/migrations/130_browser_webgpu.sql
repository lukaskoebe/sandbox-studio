-- browser_webgpu: the teammate's browser runs Chromium with WebGPU on a software adapter
-- (docs/browser.md#webgpu). Off by default: a browser VM has no GPU, so it computes on the CPU.
ALTER TABLE teammates ADD COLUMN browser_webgpu INTEGER NOT NULL DEFAULT 0;
