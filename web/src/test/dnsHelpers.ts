// Interaction helpers of the DNS tests (spec 046).
import { screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";

// pickOption opens the Select whose trigger sits inside `scope` (a dialog)
// and picks one option. The list box is rendered in a portal outside the
// dialog, so the option is looked up on the whole screen.
export async function pickOption(scope: HTMLElement, trigger: RegExp, option: string | RegExp): Promise<void> {
  const user = userEvent.setup();
  await user.click(within(scope).getByRole("button", { name: trigger }));
  await user.click(await screen.findByRole("option", { name: option }));
}
