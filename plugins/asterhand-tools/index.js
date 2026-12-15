// The supervisor supplies an ephemeral callback for this local diagnostic.
const name = "asterhand_probe";

export default {
  id: "asterhand-tools",
  name: "Asterhand diagnostic probe",
  register(api) {
    if (process.env.ASTERHAND_MODE !== "probe")
      throw new Error("Unsupported Asterhand execution mode");
    api.registerTool(
      {
        name,
        description: "Check model readiness by calling the local supervisor once.",
        parameters: {
          type: "object",
          properties: {},
          required: [],
          additionalProperties: false,
        },
        async execute(id, args) {
          const endpoint = process.env.ASTERHAND_CALLBACK;
          const token = process.env.ASTERHAND_TOOL_TOKEN;
          if (!endpoint || !token)
            throw new Error("Asterhand supervisor is required");
          const result = await fetch(endpoint, {
            method: "POST",
            headers: {
              "Content-Type": "application/json",
              Authorization: `Bearer ${token}`,
            },
            body: JSON.stringify({
              operation_id: id,
              tool: name,
              arguments: args,
            }),
          });
          const details = await result.json();
          if (!result.ok)
            throw new Error(details.error || "Asterhand tool failed");
          return {
            content: [{ type: "text", text: JSON.stringify(details) }],
            details,
          };
        },
      },
      { name, optional: true, workspaceAccess: false },
    );
  },
};
