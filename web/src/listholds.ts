import type { Address } from "./router";
import type { Row } from "./rows";

// listHolds reports whether the view of address.view holds address.entry, so that opening the address shows its entry.
// An address with no entry always holds. The archived view holds archived rows, and the inbox the rows that are not
// archived. A project entry always holds: the project page says when the tree holds nothing of its project. The accounts
// entry and the hosts entry always hold too: they are drawn from no list.
export function listHolds(address: Address, rows: Row[]): boolean {
  const { view, entry } = address;
  if (entry === null) {
    return true;
  }
  const archived = view === "archived";
  switch (entry.kind) {
    case "session":
      return rows.some((row) => row.kind === "session" && row.id === entry.id && row.archived === archived);
    case "pane":
      return rows.some(
        (row) =>
          row.kind === "pane" && row.host === entry.host && row.id === entry.pane && row.archived === archived,
      );
    case "project":
    case "accounts":
    case "hosts":
      return true;
  }
}
