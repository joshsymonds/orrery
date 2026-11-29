// The stories of ContractGlyph: the contract page's own marks, the design's, the after mark and the steelman's.

import type { Stories } from "./catalog/story";
import * as glyphs from "./contractglyphs";

export const ContractGlyph: Stories = {
  design: () => <glyphs.ContractGlyph name="design" />,
  after: () => <glyphs.ContractGlyph name="after" />,
  steel: () => <glyphs.ContractGlyph name="steel" />,
};
