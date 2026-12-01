export type ModelReasoningMetadata = Record<string, string>;

export const modelReasoningMetadataKeys = [
  "reasoning_supported",
  "reasoning_default",
  "reasoning_effort_options",
  "reasoning_effort_default",
  "reasoning_effort_aliases",
] as const;

export type ModelReasoningMetadataKey = (typeof modelReasoningMetadataKeys)[number];

const booleanKeys: ModelReasoningMetadataKey[] = ["reasoning_supported", "reasoning_default"];

function trim(value: string | undefined) {
  return (value ?? "").trim();
}

function normalizedBoolean(value: string | undefined) {
  const text = trim(value).toLowerCase();
  if (!text) return "";
  if (text === "true" || text === "false") return text;
  throw new Error("推理开关只能填写 true 或 false");
}

export function parseReasoningEffortOptions(value: string | undefined) {
  return trim(value)
    .split(",")
    .map((item) => item.trim())
    .filter(Boolean);
}

export function validateModelReasoningMetadata(values: Partial<Record<ModelReasoningMetadataKey, string>>) {
  const errors: Partial<Record<ModelReasoningMetadataKey, string>> = {};
  for (const key of booleanKeys) {
    if (!trim(values[key])) continue;
    try {
      normalizedBoolean(values[key]);
    } catch (err) {
      errors[key] = err instanceof Error ? err.message : String(err);
    }
  }

  const options = parseReasoningEffortOptions(values.reasoning_effort_options);
  if (trim(values.reasoning_effort_options) && options.length === 0) {
    errors.reasoning_effort_options = "请填写至少一个推理强度，逗号分隔";
  }

  const defaultEffort = trim(values.reasoning_effort_default);
  if (defaultEffort && options.length > 0 && !options.includes(defaultEffort)) {
    errors.reasoning_effort_default = `默认强度必须是可选值之一（${options.join(", ")}）`;
  }

  const aliases = trim(values.reasoning_effort_aliases);
  if (aliases) {
    try {
      const parsed: unknown = JSON.parse(aliases);
      if (parsed === null || typeof parsed !== "object" || Array.isArray(parsed)) {
        errors.reasoning_effort_aliases = "强度映射必须是 JSON 对象";
      } else if (Object.values(parsed as Record<string, unknown>).some((item) => typeof item !== "string")) {
        errors.reasoning_effort_aliases = "强度映射的每个目标值都必须是字符串";
      }
    } catch {
      errors.reasoning_effort_aliases = "强度映射不是合法 JSON";
    }
  }

  return errors;
}

export function modelReasoningMetadataPayload(
  existing: ModelReasoningMetadata | undefined,
  values: Partial<Record<ModelReasoningMetadataKey, string>>,
) {
  const errors = validateModelReasoningMetadata(values);
  if (Object.keys(errors).length > 0) {
    throw new Error(Object.values(errors)[0]);
  }
  const metadata: ModelReasoningMetadata = { ...(existing ?? {}) };
  for (const key of modelReasoningMetadataKeys) {
    const raw = values[key];
    if (raw === undefined) continue;
    let value = trim(raw);
    if (key === "reasoning_effort_options") {
      value = [...new Set(parseReasoningEffortOptions(value))].join(",");
    }
    if (booleanKeys.includes(key) && value) {
      value = normalizedBoolean(value);
    }
    if (value) metadata[key] = value;
    else delete metadata[key];
  }
  return metadata;
}
