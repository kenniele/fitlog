"""Generate the credential-free iPhone shortcut.

From the FitLog repository root on macOS:
    python3 deployments/build_apple_health_shortcut.py /tmp/FitLog-Health.shortcut
    shortcuts sign --mode anyone --input /tmp/FitLog-Health.shortcut --output web/public/shortcuts/FitLog-Health.shortcut
"""

import argparse
import plistlib
import uuid
from pathlib import Path


ENDPOINT = "https://fitlog.chickenkiller.com/api/v1/apple-health/sync"
METRICS = (
    ("Resting Heart Rate", "resting_heart_rate_bpm"),
    ("Respiratory Rate", "respiratory_rate"),
)


def token_string(prefix="", reference=None):
    value = {"string": prefix}
    if reference is not None:
        offset = len(prefix.encode("utf-16-le")) // 2
        value["string"] += "\ufffc"
        value["attachmentsByRange"] = {f"{{{offset}, 1}}": reference}
    return {"WFSerializationType": "WFTextTokenString", "Value": value}


def attachment(value):
    return {"WFSerializationType": "WFTextTokenAttachment", "Value": value}


def dictionary(*fields):
    # The Shortcuts dictionary editor uses 0 for Text and 3 for Number.
    return {
        "WFSerializationType": "WFDictionaryFieldValue",
        "Value": {"WFDictionaryFieldValueItems": [
            {"WFKey": token_string(name), "WFItemType": kind, "WFValue": value}
            for name, kind, value in fields
        ]},
    }


def recent_samples(sample_type):
    # Both locked rows are required for an iOS Health search with a specific type.
    return {
        "WFSerializationType": "WFContentPredicateTableTemplate",
        "Value": {
            "WFActionParameterFilterPrefix": 1,
            "WFContentPredicateBoundedDate": False,
            "WFActionParameterFilterTemplates": [
                {"Bounded": True, "Operator": 4, "Property": "Type", "Removable": False,
                 "Values": {"Enumeration": {"WFSerializationType": "WFStringSubstitutableState",
                                            "Value": sample_type}}},
                {"Bounded": True, "Operator": 1001, "Property": "Start Date", "Removable": False,
                 "Values": {"Number": "30", "Unit": 16}},
            ],
        },
    }


def workflow():
    actions = []
    questions = []

    def add(identifier, output_name=None, **parameters):
        # Stable action IDs keep the unsigned source reproducible.
        action_id = str(uuid.uuid5(uuid.NAMESPACE_URL, f"fitlog:apple-health:{len(actions)}:{identifier}")).upper()
        actions.append({"WFWorkflowActionIdentifier": f"is.workflow.actions.{identifier}",
                        "WFWorkflowActionParameters": {**parameters, "UUID": action_id}})
        return {"Type": "ActionOutput", "OutputName": output_name or "", "OutputUUID": action_id}

    def setup_text(prompt, default):
        questions.append({"Category": "Parameter", "ActionIndex": len(actions),
                          "ParameterKey": "WFTextActionText", "DefaultValue": default, "Text": prompt})
        return add("gettext", "Text", WFTextActionText=default)

    key = setup_text("Вставьте персональный ключ синхронизации из профиля FitLog.", "")
    url = setup_text("Адрес синхронизации из профиля FitLog", ENDPOINT)

    for sample_type, metric in METRICS:
        # Without input, Find Health Samples searches the Health store on the iPhone.
        add("nothing")
        samples = add("filter.health.quantity", "Health Samples",
                      WFContentItemFilter=recent_samples(sample_type),
                      WFContentItemSortProperty="Start Date", WFContentItemSortOrder="Latest First",
                      WFContentItemLimitEnabled=True, WFContentItemLimitNumber=1)
        group = str(uuid.uuid5(uuid.NAMESPACE_URL, "fitlog:repeat:" + metric)).upper()
        add("repeat.each", GroupingIdentifier=group, WFControlFlowMode=0, WFInput=attachment(samples))
        # A missing or unreadable sample means zero iterations and zero uploads.
        item = attachment({"Type": "Variable", "VariableName": "Repeat Item"})
        date = add("properties.health.quantity", "Start Date", WFInput=item,
                   WFContentItemPropertyName="Start Date")
        day = add("format.date", "Formatted Date", WFDate=attachment(date),
                  WFDateFormatStyle="Custom", WFDateFormat="Custom", WFDateFormatString="yyyy-MM-dd",
                  WFTimeFormatStyle="None")
        value = add("properties.health.quantity", "Value", WFInput=item, WFContentItemPropertyName="Value")
        number = add("number", "Number", WFNumberActionNumber=attachment(value))
        add("downloadurl", WFURL=token_string(reference=url), WFHTTPMethod="POST",
            WFHTTPBodyType="JSON", ShowHeaders=True,
            WFHTTPHeaders=dictionary(("Authorization", 0, token_string("Bearer ", key))),
            WFJSONValues=dictionary(("metric", 0, token_string(metric)),
                                    ("date", 0, token_string(reference=day)),
                                    ("value", 3, token_string(reference=number))))
        add("repeat.each", GroupingIdentifier=group, WFControlFlowMode=2)

    return {
        "WFWorkflowName": "FitLog Health",
        "WFWorkflowActions": actions,
        "WFWorkflowImportQuestions": questions,
        "WFWorkflowIcon": {"WFWorkflowIconGlyphNumber": 59511, "WFWorkflowIconStartColor": 4282601983},
        "WFWorkflowClientVersion": "2600.0",
        "WFWorkflowMinimumClientVersion": 900,
        "WFWorkflowMinimumClientVersionString": "900",
        "WFWorkflowHasShortcutInputVariables": False,
        "WFWorkflowInputContentItemClasses": [],
        "WFWorkflowOutputContentItemClasses": [],
        "WFWorkflowTypes": [],
    }


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("output", type=Path, help="Unsigned shortcut file to generate")
    args = parser.parse_args()
    args.output.write_bytes(plistlib.dumps(workflow(), fmt=plistlib.FMT_BINARY))
