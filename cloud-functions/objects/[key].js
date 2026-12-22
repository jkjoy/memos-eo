import { serve } from "../../blob-service/src/integrated.js";

export function onRequest(context) {
  return serve(context);
}
