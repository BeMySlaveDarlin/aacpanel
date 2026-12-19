// Hook-free cache of plugin action metadata shared between the action registry
// and the plugin data layer so registry.js does not import gate.js or Preact.

const metaByInstance = new Map();

export function rememberPluginInstance(inst) {
    if (!inst || !inst.id) return;
    metaByInstance.set(inst.id, {
        pluginName: inst.pluginName || inst.pluginId || inst.id,
        actions: Array.isArray(inst.actions) ? inst.actions : [],
    });
}

export function clearPluginMeta() {
    metaByInstance.clear();
}

export function pluginActionMeta(instanceId, tool) {
    if (!tool) return null;
    const fromEntry = (entry) => {
        if (!entry || !Array.isArray(entry.actions)) return null;
        const spec = entry.actions.find((a) => a && a.tool === tool);
        if (!spec) return null;
        return {
            title: spec.title || tool,
            changes: Boolean(spec.changes),
            danger: Boolean(spec.danger),
            pluginName: entry.pluginName,
        };
    };
    if (instanceId && metaByInstance.has(instanceId)) {
        const found = fromEntry(metaByInstance.get(instanceId));
        if (found) return found;
    }
    for (const entry of metaByInstance.values()) {
        const found = fromEntry(entry);
        if (found) return found;
    }
    return null;
}
