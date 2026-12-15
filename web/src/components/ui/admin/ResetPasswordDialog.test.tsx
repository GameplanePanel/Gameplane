import { describe, it, expect, vi, beforeEach } from "vitest";
import { fireEvent, render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { ResetPasswordDialog } from "./ResetPasswordDialog";

describe("ResetPasswordDialog", () => {
  beforeEach(() => {
    vi.clearAllMocks();
  });

  it("renders when open with username in title", () => {
    render(
      <ResetPasswordDialog
        open
        onOpenChange={() => {}}
        username="alice"
      />,
    );
    expect(screen.getByText("Reset password for alice")).toBeInTheDocument();
    expect(screen.getByLabelText("New password")).toBeInTheDocument();
  });

  it("does not render when closed", () => {
    render(
      <ResetPasswordDialog
        open={false}
        onOpenChange={() => {}}
        username="alice"
      />,
    );
    expect(screen.queryByText(/Reset password for/)).not.toBeInTheDocument();
  });

  it("allows password input", async () => {
    const user = userEvent.setup();
    render(
      <ResetPasswordDialog
        open
        onOpenChange={() => {}}
        username="alice"
      />,
    );
    const passwordInput = screen.getByDisplayValue("") as HTMLInputElement;
    await user.type(passwordInput, "NewSecurePass123");
    expect(passwordInput.value).toBe("NewSecurePass123");
  });

  it("shows validation error when password is empty", async () => {
    const user = userEvent.setup();
    render(
      <ResetPasswordDialog
        open
        onOpenChange={() => {}}
        username="alice"
      />,
    );
    const resetBtn = screen.getByRole("button", { name: /Reset password/i });
    await user.click(resetBtn);
    expect(screen.getByText("Password is required")).toBeInTheDocument();
  });

  it("shows validation error when password is too short", async () => {
    const user = userEvent.setup();
    render(
      <ResetPasswordDialog
        open
        onOpenChange={() => {}}
        username="alice"
      />,
    );
    const passwordInput = screen.getByDisplayValue("") as HTMLInputElement;
    await user.type(passwordInput, "Short123");
    const resetBtn = screen.getByRole("button", { name: /Reset password/i });
    await user.click(resetBtn);
    expect(screen.getByText("Must be at least 12 bytes in UTF-8.")).toBeInTheDocument();
  });

  it("accepts 12 UTF-8 bytes and rejects 11, even when there are fewer code units", async () => {
    const onReset = vi.fn();
    render(<ResetPasswordDialog open onOpenChange={() => {}} onReset={onReset} username="alice" disableSubmitUntilValid />);
    const input = screen.getByLabelText("New password");
    const submit = screen.getByRole("button",{name:"Reset password"});
    fireEvent.change(input,{target:{value:"é".repeat(5) + "x"}});
    expect(submit).toBeDisabled();
    expect(screen.getByText("At least 12 bytes in UTF-8.")).toBeVisible();
    fireEvent.change(input,{target:{value:"é".repeat(6)}});
    expect(submit).toBeEnabled();
    await userEvent.click(submit);
    expect(onReset).toHaveBeenCalledWith("é".repeat(6));
  });

  it("calls onReset with password when valid", async () => {
    const user = userEvent.setup();
    const onReset = vi.fn();
    render(
      <ResetPasswordDialog
        open
        onOpenChange={() => {}}
        username="alice"
        onReset={onReset}
      />,
    );
    const passwordInput = screen.getByDisplayValue("") as HTMLInputElement;
    await user.type(passwordInput, "NewSecurePass123");
    const resetBtn = screen.getByRole("button", { name: /Reset password/i });
    await user.click(resetBtn);
    expect(onReset).toHaveBeenCalledWith("NewSecurePass123");
  });

  it("calls onOpenChange(false) when Cancel is clicked", async () => {
    const user = userEvent.setup();
    const onOpenChange = vi.fn();
    render(
      <ResetPasswordDialog
        open
        onOpenChange={onOpenChange}
        username="alice"
      />,
    );
    const cancelBtn = screen.getByRole("button", { name: "Cancel" });
    await user.click(cancelBtn);
    expect(onOpenChange).toHaveBeenCalledWith(false);
  });

  it("disables input when isLoading is true", () => {
    render(
      <ResetPasswordDialog
        open
        onOpenChange={() => {}}
        username="alice"
        isLoading
      />,
    );
    const passwordInput = screen.getByLabelText("New password") as HTMLInputElement;
    expect(passwordInput).toBeDisabled();
  });

  it("shows loading state on reset button", () => {
    render(
      <ResetPasswordDialog
        open
        onOpenChange={() => {}}
        username="alice"
        isLoading
      />,
    );
    const resetBtn = screen.getByRole("button", { name: /Resetting/i });
    expect(resetBtn).toBeDisabled();
  });

  it("renders with empty username by default", () => {
    render(
      <ResetPasswordDialog
        open
        onOpenChange={() => {}}
      />,
    );
    expect(screen.getByText("Reset password for")).toBeInTheDocument();
  });

  it("clears password and errors when closed", async () => {
    const user = userEvent.setup();
    let isOpen = true;
    const onOpenChange = vi.fn((open) => {
      isOpen = open;
    });
    const { rerender } = render(
      <ResetPasswordDialog
        open={isOpen}
        onOpenChange={onOpenChange}
        username="alice"
      />,
    );
    const passwordInput = screen.getByLabelText("New password") as HTMLInputElement;
    await user.type(passwordInput, "Short");
    const resetBtn = screen.getByRole("button", { name: /Reset password/i });
    await user.click(resetBtn);
    expect(screen.getByText("Must be at least 12 bytes in UTF-8.")).toBeInTheDocument();

    // Simulate closing by clicking the Cancel button (which calls handleClose internally)
    const cancelBtn = screen.getByRole("button", { name: "Cancel" });
    await user.click(cancelBtn);
    isOpen = false;

    // Reopen the dialog
    rerender(
      <ResetPasswordDialog
        open={isOpen}
        onOpenChange={onOpenChange}
        username="alice"
      />,
    );
    isOpen = true;
    rerender(
      <ResetPasswordDialog
        open={isOpen}
        onOpenChange={onOpenChange}
        username="alice"
      />,
    );
    const newPasswordInput = screen.getByLabelText("New password") as HTMLInputElement;
    expect(newPasswordInput.value).toBe("");
    expect(screen.queryByText("Must be at least 12 bytes in UTF-8.")).not.toBeInTheDocument();
  });

  it("preemptively disables submit when disableSubmitUntilValid is set and password is too short", async () => {
    const user = userEvent.setup();
    render(
      <ResetPasswordDialog
        open
        onOpenChange={() => {}}
        username="alice"
        disableSubmitUntilValid
      />,
    );
    const passwordInput = screen.getByDisplayValue("") as HTMLInputElement;
    await user.type(passwordInput, "short");
    expect(screen.getByRole("button", { name: /Reset password/i })).toBeDisabled();
  });

  it("preemptively disables submit when disableSubmitUntilValid is set and password is empty", () => {
    render(
      <ResetPasswordDialog
        open
        onOpenChange={() => {}}
        username="alice"
        disableSubmitUntilValid
      />,
    );
    expect(screen.getByRole("button", { name: /Reset password/i })).toBeDisabled();
  });

  it("shows an external apiError alongside client validation", () => {
    render(
      <ResetPasswordDialog
        open
        onOpenChange={() => {}}
        username="alice"
        apiError="Cannot reset password for an OIDC-managed account"
      />,
    );
    expect(
      screen.getByText("Cannot reset password for an OIDC-managed account"),
    ).toBeInTheDocument();
  });
});
