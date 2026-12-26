import { describe, expect, it } from "vitest";
import { sanitizeCustomCss } from "./theme-sanitize";

describe("sanitizeCustomCss: control characters", () => {
  it.each([
    '.a { background: url("\u0001//evil.example/x"); }',
    ".a { background: url('\u001f//evil.example/x'); }",
    ".a { background: url(\u0002//evil.example/x); }",
    ".a { color: red; }\u0000",
  ])("rejects %j", (css) => {
    expect(sanitizeCustomCss(css)).toEqual({
      ok: false,
      error: "customCss rejected: control characters are not allowed",
    });
  });

  // The url() check trims a vertical tab, so it refuses this one first.
  it("rejects a vertical tab in front of an external reference", () => {
    expect(sanitizeCustomCss(".a { background: url(\u000b//evil.example/x); }")).toEqual({
      ok: false,
      error: "customCss rejected: external url() reference '//evil.example/x' is not allowed",
    });
  });

  it("accepts tab, line feed, form feed and carriage return", () => {
    expect(sanitizeCustomCss(".a {\r\n\tcolor: red;\f}\n")).toEqual({ ok: true });
  });
});
