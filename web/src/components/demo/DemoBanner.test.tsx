// Website demo banner (design: "Login — Demo", "Dashboard Home — Demo").
import { describe, expect, it, vi } from "vitest";
import { render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { INSTALL_GUIDE_URL } from "@/lib/links";
import { DemoBanner } from "./DemoBanner";

describe("DemoBanner", () => {
  it("says it is a demo and links to the install guide", () => {
    render(<DemoBanner />);
    expect(screen.getByRole("note")).toHaveTextContent("Demo with sample data. Changes stay in this tab and reset when you reload.");
    expect(screen.getByRole("link", { name: "Install Gameplane" })).toHaveAttribute("href", INSTALL_GUIDE_URL);
  });

  it("resets the demo", async () => {
    const onReset = vi.fn();
    render(<DemoBanner onReset={onReset} />);
    await userEvent.click(screen.getByRole("button", { name: "Reset demo" }));
    expect(onReset).toHaveBeenCalledOnce();
  });
});
