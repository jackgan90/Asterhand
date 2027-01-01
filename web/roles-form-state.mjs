import {t, localizeError, hasKey} from "./sharedweb/i18n.mjs";
import {isRevisionConflict} from "./settings-async.mjs";

export function roleErrorText(error) {
  if (error?.messageKey && hasKey(error.messageKey)) return localizeError(error);
  return error?.message || t("web.settings.save_failed");
}

export function isRoleConflict(error) {
  return isRevisionConflict(error, ["err.role.revision_conflict"]);
}

export function isArchivedError(error) {
  return error?.code === "role_archived" || error?.messageKey === "err.conv.role_archived";
}

export function isDriftStatus(sync) {
  const st = sync?.status || "";
  return st === "backend_changed" || st === "conflict" || st === "unparseable";
}

export function validateRoleNameText(trimmed) {
  if (!trimmed) return t("web.roles.name_required");
  if (Array.from(trimmed).length > 40) {
    return hasKey("err.role.invalid_name") ? t("err.role.invalid_name") : t("web.settings.save_failed");
  }
  return "";
}

export function validateRoleDescText(trimmed) {
  if (Array.from(trimmed).length > 200) {
    return hasKey("err.role.invalid_description") ? t("err.role.invalid_description") : t("web.settings.save_failed");
  }
  return "";
}

export function shortModelLabel(id) {
  return (id || "").replace(/^[^/]+\//, "");
}

export function formatInheritModelLabel(defaultModel) {
  const shortDefault = shortModelLabel(defaultModel);
  return shortDefault
    ? t("web.roles.model_inherit_named", {model: shortDefault})
    : t("web.roles.model_inherit");
}

export function hasDuplicateArchivedName(items, role) {
  if (!role?.archived) return false;
  const target = (role.name || "").trim().toLocaleLowerCase();
  if (!target) return false;
  return items.filter((i) => i.archived && (i.name || "").trim().toLocaleLowerCase() === target).length > 1;
}

export function archivedDisplayName(items, role) {
  const base = role?.name || role?.role_id || "";
  return hasDuplicateArchivedName(items, role) ? `${base} · ${String(role.role_id || "").slice(-6)}` : base;
}

export function createFormBaseline(role) {
  return {
    role_id: role.role_id,
    revision: role.revision || "",
    raw_name: role.name || "",
    name: (role.name || "").trim(),
    raw_description: role.description || "",
    description: (role.description || "").trim(),
    persona: role.persona || "",
    model_override: role.model_override || "",
  };
}

export function roleMatchesBaseline(role, baseline) {
  return (
    (role.name || "").trim() === baseline.name &&
    (role.description || "").trim() === baseline.description &&
    (role.persona || "") === baseline.persona &&
    (role.model_override || "") === baseline.model_override
  );
}

export function computeRoleMerge(detail, baseline, currentValues, {forceName = false, forceModel = false} = {}) {
  const nameDirty = (currentValues.name || "").trim() !== baseline.name;
  const descDirty = (currentValues.description || "").trim() !== baseline.description;
  const personaDirty = (currentValues.persona || "") !== baseline.persona;
  const modelDirty = (currentValues.model_override || "") !== baseline.model_override;
  const nextName = (detail.name || "").trim();
  const nextDesc = (detail.description || "").trim();
  const nextPersona = detail.persona || "";
  const nextModel = detail.model_override || "";
  const conflict =
    (nameDirty && !forceName && nextName !== baseline.name) ||
    (descDirty && nextDesc !== baseline.description) ||
    (personaDirty && nextPersona !== baseline.persona) ||
    (modelDirty && !forceModel && nextModel !== baseline.model_override);
  const nextBaseline = {...baseline};
  const applyName = !nameDirty || forceName;
  const applyDesc = !descDirty;
  const applyPersona = !personaDirty;
  const applyModel = !modelDirty || forceModel;
  if (applyName) {
    nextBaseline.raw_name = detail.name || "";
    nextBaseline.name = nextName;
  }
  if (applyDesc) {
    nextBaseline.raw_description = detail.description || "";
    nextBaseline.description = nextDesc;
  }
  if (applyPersona) nextBaseline.persona = nextPersona;
  if (applyModel) nextBaseline.model_override = nextModel;
  if (!conflict) nextBaseline.revision = detail.revision || baseline.revision;
  return {
    applyName,
    applyDesc,
    applyPersona,
    applyModel,
    nextBaseline,
    values: {
      name: detail.name || "",
      description: detail.description || "",
      persona: nextPersona,
      model_override: nextModel,
    },
  };
}
