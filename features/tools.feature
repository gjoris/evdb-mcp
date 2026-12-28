@issue-2
Feature: EV Database tools over MCP
  As an assistant helping someone pick a used EV
  I want structured EV Database specs through MCP tools
  So that I can compare realistic range, towing and heat pump per model

  Background:
    Given the EV Database site serves its pages

  Scenario: The server offers three read-only tools
    When I list the tools
    Then the tools are "compare, find_model, get_specs"
    And every tool is marked read-only

  Scenario: Find a model by a loose description
    When I call "find_model" with {"query": "EX30 extended range", "limit": 3}
    Then the result field "results.0.id" is 1910
    And the result field "results.0.model_year" is "MY24-26"

  Scenario: Get specs by id
    When I call "get_specs" with {"car": "1718"}
    Then the result field "name" is "Hyundai IONIQ 6 Long Range 2WD"
    And the result field "model_year" is "MY23-25"
    And the result field "period" is "2022-2026"
    And the result field "wltp_range_km" is 614
    And the result field "real_range_combined_cold_km" is 410
    And the result field "real_range_highway_cold_km" is 355
    And the result field "towing_weight_braked_kg" is 1500
    And the result field "heat_pump" is true
    And the result field "no_longer_for_sale" is true
    And the result field "source" is "ev-database.org"

  Scenario: Get specs by URL
    When I call "get_specs" with {"car": "https://ev-database.org/car/1106/Nissan-LEAF-40-kWh"}
    Then the result field "real_range_combined_cold_km" is 200
    And the result field "tow_hitch_possible" is false

  Scenario: Raw rows only on request
    When I call "get_specs" with {"car": "1718", "include_raw": true}
    Then the result field "raw.0.section" is "Price"

  Scenario: An invalid car reference is a tool error
    When I call "get_specs" with {"car": "https://example.com/car/1"}
    Then the result is an error containing "not an EV Database id or car URL"

  Scenario: Compare renders a table and reports failing cars per row
    When I call "compare" with {"cars": ["1718", "1106", "9999"]}
    Then the text output contains "| 1718 | Hyundai IONIQ 6 Long Range 2WD † | MY23-25 | 614 | 410 | 355 | 1500 | yes (Varies by country) |"
    And the text output contains "| 1106 | Nissan LEAF 40 kWh † | MY18-22 | 270 | 200 | 165 | 0 | yes (No, optional) |"
    And the text output contains "| 9999 | 9999 | | | | | | error: "
    And the result field "rows.2.id" is 9999

  Scenario: Compare limits the number of cars
    When I call "compare" with {"cars": []}
    Then the result is an error containing "give 1-10 cars"

  Scenario: A blocked live site falls back to the Wayback Machine
    Given the EV Database site blocks every request
    And the Wayback Machine has archived copies
    When I call "get_specs" with {"car": "1718/Hyundai-IONIQ-6-Long-Range-2WD"}
    Then the result field "source" is "wayback"
    And the result field "wltp_range_km" is 614

  Scenario: An empty query finds nothing
    When I call "find_model" with {"query": ""}
    Then the result field "results" is []

  Scenario: find_model reports a missing index
    Given the EV Database site blocks every request
    When I call "find_model" with {"query": "ioniq"}
    Then the result is an error containing "loading model index"
