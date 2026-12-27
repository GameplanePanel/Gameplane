import { DropdownItem, DropdownItemIndicator, DropdownSection } from "@heroui/react";
import { Header } from "react-aria-components";
import type { AppearanceMode } from "@/types";
import { useOptionalIntl } from "@/lib/i18n/format";

export type { AppearanceMode };

export interface AppearanceToggleProps {
  value: AppearanceMode;
  onChange: (mode: AppearanceMode) => void;
  /** D4: true while a custom-colors theme is active — mode then follows the surface color, not this toggle. */
  disabled?: boolean;
}

/**
 * Three-state appearance toggle: light, dark, system. A menu section, so it must sit inside a
 * DropdownMenu. Choosing a mode leaves the menu open, to show the result. Controlled component —
 * the caller owns persistence.
 */
export function AppearanceToggle({ value, onChange, disabled = false }: AppearanceToggleProps) {
  const intl = useOptionalIntl();
  const modes: Array<{ mode: AppearanceMode; label: string }> = [
    {
      mode: "light",
      label: intl.formatMessage({ id: "web.components.ui.appearance_toggle.light", defaultMessage: "Light", description: "Appearance toggle: label of the light mode menu item" }),
    },
    {
      mode: "dark",
      label: intl.formatMessage({ id: "web.components.ui.appearance_toggle.dark", defaultMessage: "Dark", description: "Appearance toggle: label of the dark mode menu item" }),
    },
    {
      mode: "system",
      label: intl.formatMessage({ id: "web.components.ui.appearance_toggle.system", defaultMessage: "System", description: "Appearance toggle: label of the follow-system mode menu item" }),
    },
  ];

  return (
    <DropdownSection
      selectionMode="single"
      disallowEmptySelection
      shouldCloseOnSelect={false}
      selectedKeys={[value]}
      onSelectionChange={(keys) => {
        const next = modes.find(({ mode }) => keys !== "all" && keys.has(mode));
        if (next) onChange(next.mode);
      }}
    >
      <Header className="px-2.5 pb-1 pt-2 text-xs text-muted">
        {intl.formatMessage({ id: "web.components.ui.appearance_toggle.theme", defaultMessage: "Theme", description: "Appearance toggle: small heading above the light, dark and system menu items" })}
        {disabled && (
          <span className="block">{intl.formatMessage({ id: "web.components.ui.appearance_toggle.set_by_your_surface_color", defaultMessage: "Set by your surface color", description: "Appearance toggle: note under the heading, shown while a custom theme sets the mode" })}</span>
        )}
      </Header>
      {modes.map(({ mode, label }) => (
        <DropdownItem key={mode} id={mode} textValue={label} isDisabled={disabled} className="ps-8.5">
          <DropdownItemIndicator className="start-2.5" />
          {label}
        </DropdownItem>
      ))}
    </DropdownSection>
  );
}
