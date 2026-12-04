import plistlib
import unittest

from build_apple_health_shortcut import workflow


class AppleHealthShortcutTest(unittest.TestCase):
    def test_sends_each_measurements_calendar_date(self):
        actions = plistlib.loads(plistlib.dumps(workflow()))["WFWorkflowActions"]
        dates = {}
        uploads = 0
        for action in actions:
            kind = action["WFWorkflowActionIdentifier"].split("actions.", 1)[1]
            params = action["WFWorkflowActionParameters"]
            if kind == "properties.health.quantity" and params["WFContentItemPropertyName"] == "Start Date":
                sample_date = params["UUID"]
            elif kind == "format.date":
                date_field = params["WFDate"]
                self.assertEqual(date_field["WFSerializationType"], "WFTextTokenString")
                self.assertEqual(date_field["Value"]["string"], "\ufffc")
                date_reference = date_field["Value"]["attachmentsByRange"]["{0, 1}"]
                self.assertEqual(date_reference["OutputUUID"], sample_date)
                style = params["WFDateFormatStyle"]
                if style == "Custom":
                    self.assertEqual(params["WFDateFormat"], "yyyy-MM-dd")
                else:
                    self.assertEqual(style, "ISO 8601")
                    self.assertIs(params["WFISO8601IncludeTime"], False)
                dates[params["UUID"]] = sample_date
            elif kind == "downloadurl":
                fields = params["WFJSONValues"]["Value"]["WFDictionaryFieldValueItems"]
                field = next(item for item in fields if item["WFKey"]["Value"]["string"] == "date")
                reference = field["WFValue"]["Value"]["attachmentsByRange"]["{0, 1}"]
                self.assertEqual(dates[reference["OutputUUID"]], sample_date)
                uploads += 1
        self.assertEqual(uploads, 2)
