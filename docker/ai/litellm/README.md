Python SDK, Proxy Server (LLM Gateway) to call 100+ LLM APIs in OpenAI format - [Bedrock, Azure, OpenAI, VertexAI, Cohere, Anthropic, Sagemaker, HuggingFace, Replicate, Groq]

## Authentication

Save a strong, randomly generated `LITELLM_MASTER_KEY` in an owner-private file
with mode `0600`. Reference it under `secrets` for `ai/litellm` in
`config/profiles/<hostname>/services.yaml`.
LiteLLM refuses to start without a safe master key. Keep this key separate from
the upstream provider API keys and never commit it.

Configure gateway clients with this key as their LiteLLM API key; requests use
`Authorization: Bearer <key>`. Recreate `ai/litellm` after changing the environment.
The local `/health/liveliness` check does not require authentication.

## References

- Home: [LiteLLM - Getting Started | liteLLM](https://docs.litellm.ai/)
- Source: [GitHub - BerriAI/litellm: The fastest, litest AI Gateway. Rust core with Python SDK. Call 100+ LLM APIs in OpenAI (or native) format with cost tracking, guardrails, load balancing, and logging [Bedrock, Azure, OpenAI, Anthropic, OpenAI, VertexAI, vLLM, Nvidia NIM]](https://github.com/BerriAI/litellm)
- Proxy Deploy: [Production Deployment | liteLLM](https://docs.litellm.ai/docs/proxy/deploy)
- Docker Quick Start: [Quickstart | liteLLM](https://docs.litellm.ai/docs/proxy/docker_quick_start)
