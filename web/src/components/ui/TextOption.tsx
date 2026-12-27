import { ListBoxItem } from "@heroui/react";

// HeroUI wraps even plain labels in a render function. React Aria needs the
// matching text to navigate a collection by typing its translated labels.
export function TextOption({ id, children, isDisabled }: {
  id: string | number;
  children: string;
  isDisabled?: boolean;
}) {
  return <ListBoxItem id={id} textValue={children} isDisabled={isDisabled}>{children}</ListBoxItem>;
}
