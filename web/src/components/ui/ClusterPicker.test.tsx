import { useState } from "react";
import { describe, expect, it, vi } from "vitest";
import { render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { ClusterPicker, type ClusterPickerProps } from "./ClusterPicker";
import type { ClusterChoice } from "@/lib/useClusterChoices";

const pools: ClusterChoice[] = [
  { name: "games", hint: "10.0.0.10-10.0.0.20" },
  { name: "lan", tag: "In use" },
];

type Overrides = Partial<Omit<ClusterPickerProps, "choices">> & { choices?: Partial<ClusterPickerProps["choices"]> };

function setup({ value: start = "", choices, onChange = vi.fn(), ...props }: Overrides = {}) {
  const retry = vi.fn();
  function Host() {
    const [value, setValue] = useState(start);
    return (
      <ClusterPicker label="Pool" noChoice={{ label: "No pool" }} {...props} value={value}
        onChange={(next) => { onChange(next); setValue(next); }}
        choices={{ status: "list", partial: false, items: pools, retry, ...choices }} />
    );
  }
  render(<Host />);
  return { onChange, retry, user: userEvent.setup() };
}

const trigger = () => screen.getByRole("button", { name: /Pool/ });
const box = () => screen.getByRole("textbox", { name: "Pool" });
const optionTexts = () => screen.getAllByRole("option").map((o) => o.textContent);

describe("ClusterPicker", () => {
  it("lists no choice first, the names with their hints, and Type a name last", async () => {
    const { user, onChange } = setup();
    expect(trigger()).toHaveTextContent("No pool");
    await user.click(trigger());
    expect(optionTexts()).toEqual(["No pool", "games10.0.0.10-10.0.0.20", "lanIn use", "Type a name"]);
    await user.click(screen.getByRole("option", { name: /games/ }));
    expect(onChange).toHaveBeenLastCalledWith("games");
    expect(trigger()).toHaveTextContent("games");
    expect(trigger()).not.toHaveTextContent("10.0.0.10");
  });

  it("clears the value with the no-choice entry", async () => {
    const { user, onChange } = setup({ value: "games" });
    await user.click(trigger());
    await user.click(screen.getByRole("option", { name: "No pool" }));
    expect(onChange).toHaveBeenLastCalledWith("");
  });

  it("has no empty entry when a name is required", async () => {
    const { user } = setup({ value: "games", noChoice: undefined });
    await user.click(trigger());
    expect(optionTexts()).toHaveLength(3);
  });

  it("types a name in place, holding the current value, and goes back to the list", async () => {
    const { user, onChange } = setup({ value: "games" });
    await user.click(trigger());
    await user.click(screen.getByRole("option", { name: "Type a name" }));
    expect(onChange).not.toHaveBeenCalled();
    expect(box()).toHaveValue("games");
    expect(box()).toHaveFocus();
    await user.type(box(), "-2");
    expect(onChange).toHaveBeenLastCalledWith("games-2");
    await user.click(screen.getByRole("button", { name: "Back to the list: Pool" }));
    expect(trigger()).toHaveTextContent("games-2");
    expect(trigger()).toHaveFocus();
  });

  it("keeps a saved name that is not in the list and marks it", async () => {
    const { user } = setup({ value: "old" });
    expect(trigger()).toHaveTextContent("old");
    await user.click(trigger());
    expect(screen.getByRole("option", { name: /old/ })).toHaveTextContent("Not found in the cluster");
    expect(screen.getByRole("option", { name: /old/ })).toHaveAttribute("aria-selected", "true");
  });

  it("does not call a name missing while the list is incomplete", async () => {
    const { user } = setup({ value: "old", choices: { partial: true } });
    expect(screen.getAllByText(/Some names may be missing/).length).toBeGreaterThan(0);
    await user.click(trigger());
    expect(screen.queryByText("Not found in the cluster")).not.toBeInTheDocument();
  });

  it("searches above ten names and keeps the first and last entries", async () => {
    const items = Array.from({ length: 11 }, (_, i) => ({ name: `pool-${i}` }));
    const { user } = setup({ choices: { items } });
    await user.click(trigger());
    await user.type(screen.getByRole("searchbox", { name: "Search Pool" }), "l-7");
    expect(optionTexts()).toEqual(["No pool", "pool-7", "Type a name"]);
  });

  it("has no search box for ten names", async () => {
    const { user } = setup({ choices: { items: Array.from({ length: 10 }, (_, i) => ({ name: `pool-${i}` })) } });
    await user.click(trigger());
    expect(screen.queryByRole("searchbox")).not.toBeInTheDocument();
  });

  it("is disabled with the saved name while the list loads", () => {
    setup({ value: "games", choices: { status: "loading", items: [] } });
    expect(trigger()).toBeDisabled();
    expect(trigger()).toHaveTextContent("games");
    expect(screen.getByRole("status")).toHaveTextContent("Loading the list from the cluster");
  });

  it("falls back to a text box with Retry when the list is unavailable", async () => {
    const { user, onChange, retry } = setup({ choices: { status: "unavailable", items: [] } });
    expect(screen.getByRole("status")).toHaveTextContent("The list is not available");
    expect(box()).toHaveAccessibleDescription(/The list is not available/);
    await user.type(box(), "x");
    expect(onChange).toHaveBeenLastCalledWith("x");
    await user.click(screen.getByRole("button", { name: "Retry: Pool" }));
    expect(retry).toHaveBeenCalledOnce();
  });

  it("falls back to a text box without Retry when the cluster has no names", () => {
    setup({ choices: { status: "empty", items: [] } });
    expect(box()).toHaveAccessibleDescription(/nothing to choose from/);
    expect(screen.queryByRole("button")).not.toBeInTheDocument();
  });

  it("shows only a text box with the given note when asked to", () => {
    setup({ textOnly: "Saved but not applied." });
    expect(box()).toHaveAccessibleDescription("Saved but not applied.");
    expect(screen.queryByRole("button")).not.toBeInTheDocument();
  });

  it.each([["list", "button"], ["unavailable", "textbox"]] as const)("keeps an error attached in the %s state", (status, role) => {
    setup({ error: "Not saved.", hint: "Pick one.", choices: { status } });
    const control = role === "button" ? trigger() : box();
    expect(control).toHaveAccessibleDescription(/Not saved\./);
    expect(control).toHaveAccessibleDescription(/Pick one\./);
  });

  it("can be operated with the keyboard", async () => {
    const { user, onChange } = setup();
    await user.tab();
    expect(trigger()).toHaveFocus();
    await user.keyboard("{Enter}");
    await screen.findByRole("listbox");
    await user.keyboard("{ArrowDown}{Enter}");
    expect(onChange).toHaveBeenLastCalledWith("games");
  });

  it("offers no way to change a disabled field", () => {
    setup({ disabled: true, choices: { status: "unavailable" } });
    expect(box()).toBeDisabled();
    expect(screen.queryByRole("button")).not.toBeInTheDocument();
  });
});
