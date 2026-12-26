import { describe, it, expect, vi, beforeEach } from "vitest";
import { act, render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { EditUserDialog } from "./EditUserDialog";

describe("EditUserDialog", () => {
  beforeEach(() => {
    vi.clearAllMocks();
  });

  it("renders when open", () => {
    render(
      <EditUserDialog
        open
        onOpenChange={() => {}}
      />,
    );
    expect(screen.getByText("Edit user")).toBeInTheDocument();
    expect(screen.getByLabelText("Display name")).toBeInTheDocument();
    expect(screen.getByLabelText("Email")).toBeInTheDocument();
    expect(screen.getByLabelText("Primary role")).toBeInTheDocument();
  });

  it("does not render when closed", () => {
    render(
      <EditUserDialog
        open={false}
        onOpenChange={() => {}}
      />,
    );
    expect(screen.queryByText("Edit user")).not.toBeInTheDocument();
  });

  it("populates fields with initial values", () => {
    render(
      <EditUserDialog
        open
        onOpenChange={() => {}}
        displayName="Alice Operator"
        email="alice@example.com"
        role="admin"
      />,
    );
    const displayNameInput = screen.getByDisplayValue("Alice Operator");
    const emailInput = screen.getByDisplayValue("alice@example.com");
    expect(displayNameInput).toBeInTheDocument();
    expect(emailInput).toBeInTheDocument();
  });

  it("allows editing display name", async () => {
    const user = userEvent.setup();
    render(
      <EditUserDialog
        open
        onOpenChange={() => {}}
        displayName="Alice Operator"
        email="alice@example.com"
      />,
    );
    const displayNameInput = screen.getByDisplayValue("Alice Operator") as HTMLInputElement;
    await user.clear(displayNameInput);
    await user.type(displayNameInput, "Alice Admin");
    expect(displayNameInput.value).toBe("Alice Admin");
  });

  it("allows editing email", async () => {
    const user = userEvent.setup();
    render(
      <EditUserDialog
        open
        onOpenChange={() => {}}
        displayName="Alice"
        email="alice@example.com"
      />,
    );
    const emailInput = screen.getByDisplayValue("alice@example.com") as HTMLInputElement;
    await user.clear(emailInput);
    await user.type(emailInput, "newalice@example.com");
    expect(emailInput.value).toBe("newalice@example.com");
  });

  it("shows validation error when display name is empty", async () => {
    const user = userEvent.setup();
    render(
      <EditUserDialog
        open
        onOpenChange={() => {}}
        displayName="Alice"
        email="alice@example.com"
      />,
    );
    const displayNameInput = screen.getByDisplayValue("Alice") as HTMLInputElement;
    await user.clear(displayNameInput);
    const saveBtn = screen.getByRole("button", { name: /Save changes/i });
    await user.click(saveBtn);
    expect(screen.getByText("Display name is required")).toBeInTheDocument();
  });

  it("shows validation error when email is empty", async () => {
    const user = userEvent.setup();
    render(
      <EditUserDialog
        open
        onOpenChange={() => {}}
        displayName="Alice"
        email="alice@example.com"
      />,
    );
    const emailInput = screen.getByDisplayValue("alice@example.com") as HTMLInputElement;
    await user.clear(emailInput);
    const saveBtn = screen.getByRole("button", { name: /Save changes/i });
    await user.click(saveBtn);
    expect(screen.getByText("Email is required")).toBeInTheDocument();
  });

  it("calls onSave with correct data when valid", async () => {
    const user = userEvent.setup();
    const onSave = vi.fn();
    render(
      <EditUserDialog
        open
        onOpenChange={() => {}}
        displayName="Alice"
        email="alice@example.com"
        role="admin"
        onSave={onSave}
      />,
    );
    const displayNameInput = screen.getByDisplayValue("Alice") as HTMLInputElement;
    await user.clear(displayNameInput);
    await user.type(displayNameInput, "Alice Updated");
    const saveBtn = screen.getByRole("button", { name: /Save changes/i });
    await user.click(saveBtn);
    expect(onSave).toHaveBeenCalledWith("Alice Updated", "alice@example.com", "admin");
  });

  it("calls onOpenChange(false) when Cancel is clicked", async () => {
    const user = userEvent.setup();
    const onOpenChange = vi.fn();
    render(
      <EditUserDialog
        open
        onOpenChange={onOpenChange}
        displayName="Alice"
        email="alice@example.com"
      />,
    );
    const cancelBtn = screen.getByRole("button", { name: "Cancel" });
    await user.click(cancelBtn);
    expect(onOpenChange).toHaveBeenCalledWith(false);
  });

  it("disables inputs when isLoading is true", () => {
    render(
      <EditUserDialog
        open
        onOpenChange={() => {}}
        displayName="Alice"
        email="alice@example.com"
        isLoading
      />,
    );
    const inputs = screen.getAllByRole("textbox") as HTMLInputElement[];
    inputs.forEach((input) => {
      expect(input).toBeDisabled();
    });
  });

  it("shows loading state on save button", () => {
    render(
      <EditUserDialog
        open
        onOpenChange={() => {}}
        displayName="Alice"
        email="alice@example.com"
        isLoading
      />,
    );
    const saveBtn = screen.getByRole("button", { name: /Saving/i });
    expect(saveBtn).toBeDisabled();
  });

  it("accepts custom roles list", () => {
    render(
      <EditUserDialog
        open
        onOpenChange={() => {}}
        role="operator"
        roles={["admin", "operator", "viewer", "custom"]}
      />,
    );
    expect(screen.getByText("Primary role")).toBeInTheDocument();
  });

  it("shows the username as a description when provided", () => {
    render(
      <EditUserDialog
        open
        onOpenChange={() => {}}
        username="alice"
        displayName="Alice"
        email="alice@example.com"
      />,
    );
    expect(screen.getByText("alice")).toBeInTheDocument();
  });

  it("renders extraContent below the role select", () => {
    render(
      <EditUserDialog
        open
        onOpenChange={() => {}}
        displayName="Alice"
        email="alice@example.com"
        extraContent={<div>Namespace grants go here</div>}
      />,
    );
    expect(screen.getByText("Namespace grants go here")).toBeInTheDocument();
  });

  it("shows an external apiError alongside client validation", () => {
    render(
      <EditUserDialog
        open
        onOpenChange={() => {}}
        displayName="Alice"
        email="alice@example.com"
        apiError="Permission denied"
      />,
    );
    expect(screen.getByText("Permission denied")).toBeInTheDocument();
  });

  it("disables save when nothing has changed from the initial values", () => {
    render(
      <EditUserDialog
        open
        onOpenChange={() => {}}
        displayName="Alice"
        email="alice@example.com"
        role="operator"
      />,
    );
    expect(screen.getByRole("button", { name: /Save changes/i })).toBeDisabled();
  });

  it("selects the reserved role by its displayed name using only the keyboard", async () => {
    const user = userEvent.setup();
    const save = vi.fn();
    render(
      <EditUserDialog open onOpenChange={() => {}} onSave={save} contactFieldsOptional
        role="operator" roles={["operator", "viewer", "@assigned-servers-only"]} />,
    );
    act(() => screen.getByRole("button", { name: /operator/ }).focus());
    await user.keyboard("assign");
    expect(await screen.findByText("Sign in and use explicitly assigned servers.")).toBeInTheDocument();
    const accept = screen.getByRole("button", { name: "Save changes" });
    act(() => accept.focus());
    await user.keyboard("{Enter}");
    expect(save).toHaveBeenCalledWith("", "", "@assigned-servers-only");
  });

  it("keeps the reserved role distinct from a similarly named custom role", async () => {
    const user = userEvent.setup();
    const save = vi.fn();
    render(
      <EditUserDialog open onOpenChange={() => {}} onSave={save} contactFieldsOptional
        role="assigned-servers-only" roles={["assigned-servers-only", "@assigned-servers-only"]} />,
    );
    await user.click(screen.getByRole("button", { name: /assigned-servers-only/ }));
    expect(screen.getByRole("option", { name: "assigned-servers-only" })).toBeInTheDocument();
    await user.click(screen.getByRole("option", { name: "Assigned servers only" }));
    expect(screen.getByText("Sign in and use explicitly assigned servers.")).toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: /Save changes/ }));
    expect(save).toHaveBeenCalledWith("", "", "@assigned-servers-only");
  });

  it("withdraws a revoked role choice without discarding the contact draft", async () => {
    const user = userEvent.setup();
    const onSave = vi.fn();
    const edit = (roles: string[]) => (
      <EditUserDialog open onOpenChange={() => {}} onSave={onSave} contactFieldsOptional
        displayName="Alice" role="operator" roles={roles} />
    );
    const {rerender} = render(edit(["operator", "viewer"]));
    await user.type(screen.getByLabelText("Display name"), " Example");
    await user.click(screen.getByRole("button", {name: /operator/}));
    await user.click(screen.getByRole("option", {name: "viewer"}));
    rerender(edit(["operator"]));
    expect(screen.getByLabelText("Display name")).toHaveValue("Alice Example");
    const save = screen.getByRole("button", {name: "Save changes"});
    expect(save).toBeDisabled();
    await user.click(save);
    expect(onSave).not.toHaveBeenCalled();
    rerender(edit(["operator", "viewer"]));
    expect(save).toBeDisabled();
    await user.click(screen.getByLabelText("Primary role"));
    await user.click(screen.getByRole("option", {name: "operator"}));
    await user.click(save);
    expect(onSave).toHaveBeenCalledWith("Alice Example", "", "operator");
  });

  it("warns and blocks save on a self-demotion from a user-management role", async () => {
    const user = userEvent.setup();
    render(
      <EditUserDialog
        open
        onOpenChange={() => {}}
        displayName="Root"
        email="root@example.com"
        role="operator"
        roles={["admin", "operator", "viewer"]}
        isMe
        roleGrantsUserManagement={(r) => r !== "viewer"}
      />,
    );
    // HeroUI Select uses a trigger button and popover
    const selectTrigger = screen.getByRole("button", { name: /operator/i });
    await user.click(selectTrigger);
    const viewerOption = screen.getByRole("option", { name: /viewer/i });
    await user.click(viewerOption);
    expect(
      screen.getByText(/remove your own ability to manage users/i),
    ).toBeInTheDocument();
    expect(screen.getByRole("button", { name: /Save changes/i })).toBeDisabled();
  });
});
