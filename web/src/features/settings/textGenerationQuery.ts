import { queryOptions, type QueryClient } from "@tanstack/react-query";
import { clientApi, localQueryClient } from "@/api/client";
import type {
  TextGenerationSettings,
  TextGenerator,
  TextGeneratorInput,
  TextGeneratorModel,
  TextGeneratorModelsInput,
  TextGeneratorTestInput,
  TextGeneratorTestResult,
} from "@/api/types.gen";

export const textGeneratorsQuery = queryOptions({
  queryKey: ["text-generators"],
  queryFn: ({ client, signal }) =>
    clientApi<TextGenerator[]>(
      client,
      "/text-generators",
      undefined,
      undefined,
      signal,
    ),
});

export const textGenerationSettingsQuery = queryOptions({
  queryKey: ["text-generation-settings"],
  queryFn: ({ client, signal }) =>
    clientApi<TextGenerationSettings>(
      client,
      "/settings/text-generation",
      undefined,
      undefined,
      signal,
    ),
});

export function fetchTextGeneratorModels(
  id: string,
  refresh = false,
  signal?: AbortSignal,
  client: QueryClient = localQueryClient,
) {
  const suffix = refresh ? "?refresh=true" : "";
  return clientApi<TextGeneratorModel[]>(
    client,
    `/text-generators/${encodeURIComponent(id)}/models${suffix}`,
    undefined,
    "GET",
    signal,
  );
}

export function listTextGeneratorModels(
  input: TextGeneratorModelsInput,
  signal?: AbortSignal,
  client: QueryClient = localQueryClient,
) {
  return clientApi<TextGeneratorModel[]>(
    client,
    "/text-generators/models",
    input,
    "POST",
    signal,
  );
}

export function createTextGenerator(
  input: TextGeneratorInput,
  client: QueryClient = localQueryClient,
) {
  return clientApi<TextGenerator>(client, "/text-generators", input, "POST");
}

export function updateTextGenerator(
  id: string,
  input: TextGeneratorInput,
  client: QueryClient = localQueryClient,
) {
  return clientApi<TextGenerator>(
    client,
    `/text-generators/${encodeURIComponent(id)}`,
    input,
    "PUT",
  );
}

export function setTextGeneratorEnabled(
  id: string,
  enabled: boolean,
  client: QueryClient = localQueryClient,
) {
  return clientApi<TextGenerator>(
    client,
    `/text-generators/${encodeURIComponent(id)}/enabled`,
    { enabled },
    "PATCH",
  );
}

export function deleteTextGenerator(
  id: string,
  client: QueryClient = localQueryClient,
) {
  return clientApi<{ deleted: boolean }>(
    client,
    `/text-generators/${encodeURIComponent(id)}`,
    undefined,
    "DELETE",
  );
}

export function testTextGenerator(
  input: TextGeneratorTestInput,
  client: QueryClient = localQueryClient,
) {
  return clientApi<TextGeneratorTestResult>(
    client,
    "/text-generators/test",
    input,
    "POST",
  );
}

export function saveTextGenerationSettings(
  input: TextGenerationSettings,
  client: QueryClient = localQueryClient,
) {
  return clientApi<TextGenerationSettings>(
    client,
    "/settings/text-generation",
    input,
    "PUT",
  );
}
