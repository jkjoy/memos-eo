import { getStore } from "@edgeone/pages-blob";
import { handleIntegrated } from "./objects.js";

export function serve(context) {
  return handleIntegrated(context, getStore);
}
