// The stories of RenameField: the Rename field over the inbox in the states it draws: a title filled in, a blank title that
// cannot be saved, a call in flight, and a refusal's reason under the field.

import type { Stories } from "./catalog/story";
import { RenameField as RenameFieldView } from "./renamefield";

const noop = () => {};

export const RenameField: Stories = {
  filled: () => <RenameFieldView title="notes" note="" saving={false} onSave={noop} onCancel={noop} />,
  blank: () => <RenameFieldView title="" note="" saving={false} onSave={noop} onCancel={noop} />,
  saving: () => <RenameFieldView title="renamed notes" note="" saving={true} onSave={noop} onCancel={noop} />,
  refused: () => (
    <RenameFieldView
      title="far too long"
      note="Not renamed: title: too long Nothing changed."
      saving={false}
      onSave={noop}
      onCancel={noop}
    />
  ),
};
