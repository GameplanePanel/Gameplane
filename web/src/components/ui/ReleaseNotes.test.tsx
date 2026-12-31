import { afterEach, describe, expect, it, vi } from "vitest";
import { render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { importantNote } from "@/test/moduleNotes";
import { ReleaseNotes } from "./ReleaseNotes";

afterEach(() => { vi.restoreAllMocks(); });

const show = (notes: string) => render(<ReleaseNotes notes={notes} />).container;

describe("ReleaseNotes", () => {
  it("shows paragraphs, lists, bold, code and a command inside a list item", () => {
    const box = show(importantNote + "\n\n- first `one`\n- second\n\n3. third");
    expect(screen.getByText("before").tagName).toBe("STRONG");
    expect(screen.getByText("one").tagName).toBe("CODE");
    expect(box.querySelectorAll("ol, ul")).toHaveLength(3);
    const command = box.querySelector("ol pre");
    expect(command).toHaveTextContent("kubectl -n gameplane-games exec my-server-0 -- cp -r /old /data/world");
    expect(command?.textContent).not.toMatch(/`|^\s/);
    expect(box.querySelectorAll("ol")[1]).toHaveAttribute("start", "3");
  });

  it("shows where a link leads and opens it outside the dashboard", () => {
    show("Read [the guide](https://example.com/a/b) now");
    const link = screen.getByRole("link", { name: /the guide: example\.com\/a\/b.*new tab/ });
    expect(link).toHaveAttribute("href", "https://example.com/a/b");
    expect(link).toHaveAttribute("target", "_blank");
    expect(link.getAttribute("rel")).toContain("noopener");
  });

  it.each([
    "<img src=x onerror=alert(1)>",
    "<script>alert(1)</script>",
    "<b>bold</b> &amp; <iframe src='https://evil.example'></iframe>",
    "![picture](https://evil.example/x.png)",
    "[click](javascript:alert(1))",
    "[click](JAVASCRIPT:alert(1))",
    "[click](data:text/html,x)",
    "[click](http://example.com)",
    "[click](//example.com)",
    "[click](/admin)",
    "[click](https://good.example@evil.example/)",
    "[click](https://)",
    "# heading",
    "| a | b |",
    "**open",
    "`open",
    "1.5 GB of space",
  ])("keeps %s as typed", (notes) => {
    const box = show(notes);
    expect(box.textContent).toBe(notes);
    expect(box.querySelector("a, img, script, iframe, b, h1, table, ol, strong, code")).toBeNull();
  });

  it("shows an unclosed command block as typed", () => {
    const box = show("before\n```sh\nrm -rf /data");
    expect(box.querySelector("pre")).toBeNull();
    expect(box).toHaveTextContent("before ```sh rm -rf /data");
  });

  it("keeps marks inside a command block", () => {
    const box = show("```\n**a** <b>\n\n- [x](https://example.com)\n```");
    expect(box.querySelector("pre")?.textContent).toBe("**a** <b>\n\n- [x](https://example.com)");
    expect(box.querySelector("a, strong, ul")).toBeNull();
  });

  it("stays fast and bounded with hostile input of the largest size", () => {
    const started = performance.now();
    for (const piece of ["**", "`", "[", "- ", "```\n", "[a](https://", "  - x\n", "\n"]) {
      const box = show(piece.repeat(8192 / piece.length));
      expect(box.querySelectorAll("a")).toHaveLength(0);
    }
    show("a".repeat(8192));
    expect(performance.now() - started).toBeLessThan(5_000);
  });

  it("copies a command, and says so when the browser refuses", async () => {
    const user = userEvent.setup();
    const write = vi.spyOn(navigator.clipboard, "writeText").mockResolvedValue();
    show("```\nkubectl get pods\n```");
    await user.click(screen.getByRole("button", { name: "Copy" }));
    expect(write).toHaveBeenCalledWith("kubectl get pods");
    expect(await screen.findByRole("button", { name: "Copied" })).toBeVisible();
    write.mockRejectedValue(new Error("denied"));
    await user.click(screen.getByRole("button", { name: "Copied" }));
    expect(await screen.findByText(/Could not copy/)).toBeVisible();
  });
});
