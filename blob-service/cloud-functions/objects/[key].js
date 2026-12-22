import { getStore } from "@edgeone/pages-blob";
import { handleObject } from "../../src/objects.js";

export function onRequest(context) {
  return handleObject(context, getStore);
}
