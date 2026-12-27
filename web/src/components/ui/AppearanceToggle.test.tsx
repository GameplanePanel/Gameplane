import { describe, it, expect, vi } from "vitest";
import { Dropdown, DropdownMenu, DropdownPopover, DropdownTrigger } from "@heroui/react";
import { render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { AppearanceToggle, type AppearanceToggleProps } from "./AppearanceToggle";

// A menu section only renders inside a menu.
function InMenu(props: AppearanceToggleProps) {
  return (
    <Dropdown defaultOpen>
      <DropdownTrigger>Menu</DropdownTrigger>
      <DropdownPopover>
        <DropdownMenu>
          <AppearanceToggle {...props} />
        </DropdownMenu>
      </DropdownPopover>
    </Dropdown>
  );
}

const item = (name: string) => screen.getByRole("menuitemradio", { name });

describe("AppearanceToggle", () => {
  it("renders light, dark and system under a Theme heading", () => {
    render(<InMenu value="light" onChange={vi.fn()} />);

    expect(screen.getByRole("group", { name: "Theme" })).toBeInTheDocument();
    expect(screen.getAllByRole("menuitemradio").map((el) => el.textContent)).toEqual([
      "Light",
      "Dark",
      "System",
    ]);
  });

  it("checks only the current value", () => {
    const { rerender } = render(<InMenu value="light" onChange={vi.fn()} />);

    expect(item("Light")).toHaveAttribute("aria-checked", "true");
    expect(item("Dark")).toHaveAttribute("aria-checked", "false");
    expect(item("System")).toHaveAttribute("aria-checked", "false");

    rerender(<InMenu value="dark" onChange={vi.fn()} />);
    expect(item("Light")).toHaveAttribute("aria-checked", "false");
    expect(item("Dark")).toHaveAttribute("aria-checked", "true");
    expect(item("System")).toHaveAttribute("aria-checked", "false");
  });

  it("calls onChange and keeps the menu open when an item is clicked", async () => {
    const onChange = vi.fn();
    render(<InMenu value="light" onChange={onChange} />);

    await userEvent.click(item("Dark"));

    expect(onChange).toHaveBeenCalledWith("dark");
    expect(screen.getByRole("menu")).toBeInTheDocument();
  });

  it("cycles through light → dark → system", async () => {
    const onChange = vi.fn();
    const { rerender } = render(<InMenu value="light" onChange={onChange} />);

    await userEvent.click(item("Dark"));
    expect(onChange).toHaveBeenLastCalledWith("dark");

    rerender(<InMenu value="dark" onChange={onChange} />);
    await userEvent.click(item("System"));
    expect(onChange).toHaveBeenLastCalledWith("system");

    rerender(<InMenu value="system" onChange={onChange} />);
    await userEvent.click(item("Light"));
    expect(onChange).toHaveBeenLastCalledWith("light");
  });

  it("disables all three items and adds the surface-color note when disabled", () => {
    render(<InMenu value="dark" onChange={vi.fn()} disabled />);

    for (const name of ["Light", "Dark", "System"]) {
      expect(item(name)).toHaveAttribute("aria-disabled", "true");
    }
    expect(screen.getByText("Set by your surface color")).toBeInTheDocument();
  });

  it("does not call onChange when a disabled item is clicked", async () => {
    const onChange = vi.fn();
    render(<InMenu value="dark" onChange={onChange} disabled />);
    await userEvent.click(item("Light"));
    expect(onChange).not.toHaveBeenCalled();
  });
});
