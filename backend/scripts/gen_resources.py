#!/usr/bin/env python3
"""Generates the repetitive HTTP layer of master-data resources (FND-10, first version).

For every resource defined in RESOURCES it writes
  api/openapi/modules/<module>-<stem>.yaml   the contract: list / create / get / replace / delete with declared access
  internal/api/v1/<stem>_gen.go              the handlers, which call the resource's service and map errors to problems

What stays handwritten per resource (see years_map.go and friends): converting between the generated API types and
the domain types, and parsing the resource's own list filters. Run from backend/:  python3 scripts/gen_resources.py
Then `make api-gen` (from the repo root) to regenerate the Go and TypeScript clients from the contract.
"""
import pathlib
import subprocess
import sys

sys.path.insert(0, str(pathlib.Path(__file__).resolve().parent))
from resource_dsl import maps, schemas  # noqa: E402

ROOT = pathlib.Path(__file__).resolve().parent.parent

RESOURCES = [
    dict(
        stem="years", nouns="academic years", module="aca", name="AcademicYear", plural="AcademicYears", path="/academic-years", idParam="yearId",
        perm="aca.academic_years", pkg="years", domain="Year", field="academicYears", noun="academic year", in_use=True,
        sort="code, name, startDate, endDate, createdAt",
        filters=[("status", "string", "enum: [active, inactive]"), ("isCurrent", "boolean", "")],
        entity_required="id, code, name, startDate, endDate, isCurrent, remarks, status, createdAt, updatedAt",
        entity="""
        id: { type: string, format: uuid }
        code: { type: string, maxLength: 20 }
        name: { type: string, maxLength: 100 }
        startDate: { type: string, format: date }
        endDate: { type: string, format: date }
        isCurrent: { type: boolean }
        remarks: { type: string, nullable: true, maxLength: 500 }
        status: { type: string, enum: [active, inactive] }
        createdAt: { type: string, format: date-time }
        updatedAt: { type: string, format: date-time }""",
        input_required="code, name, startDate, endDate",
        input="""
        code: { type: string, maxLength: 20 }
        name: { type: string, maxLength: 100 }
        startDate: { type: string, format: date }
        endDate: { type: string, format: date, description: Must be after the start date and must not overlap another year. }
        isCurrent: { type: boolean, default: false, description: Only one year can be current; it must be active. }
        remarks: { type: string, nullable: true, maxLength: 500 }
        status: { type: string, enum: [active, inactive], default: active }""",
    ),
    dict(
        stem="terms", nouns="academic terms", module="aca", name="AcademicTerm", plural="AcademicTerms", path="/academic-terms", idParam="termId",
        perm="aca.academic_terms", pkg="terms", domain="Term", field="academicTerms", noun="academic term", in_use=False,
        sort="code, title, startDate, endDate, createdAt",
        filters=[("yearId", "string", "format: uuid")],
        entity_required="id, yearId, yearName, code, title, startDate, endDate, days, color, createdAt, updatedAt",
        entity="""
        id: { type: string, format: uuid }
        yearId: { type: string, format: uuid }
        yearName: { type: string }
        code: { type: string, maxLength: 20 }
        title: { type: string, maxLength: 100 }
        startDate: { type: string, format: date }
        endDate: { type: string, format: date }
        days: { type: integer, description: "Number of days, counting both end dates." }
        color: { type: string, nullable: true, pattern: '^#[0-9A-Fa-f]{6}$' }
        createdAt: { type: string, format: date-time }
        updatedAt: { type: string, format: date-time }""",
        input_required="yearId, code, title, startDate, endDate",
        input="""
        yearId: { type: string, format: uuid }
        code: { type: string, maxLength: 20, description: Unique within the year. }
        title: { type: string, maxLength: 100 }
        startDate: { type: string, format: date, description: Inside the academic year. }
        endDate: { type: string, format: date, description: Inside the academic year; terms of one year must not overlap. }
        color: { type: string, nullable: true, pattern: '^#[0-9A-Fa-f]{6}$' }""",
    ),
    dict(
        stem="classes", nouns="classes", module="aca", name="SchoolClass", plural="SchoolClasses", path="/classes", idParam="classId",
        perm="aca.classes", pkg="classes", domain="Class", field="classes", noun="class", in_use=True,
        sort="code, name, displayOrder, youngestAgeMonths, createdAt",
        filters=[("status", "string", "enum: [active, inactive]")],
        entity_required="id, code, name, divisionId, divisionName, displayOrder, youngestAgeMonths, oldestAgeMonths, description, status, createdAt, updatedAt",
        entity="""
        id: { type: string, format: uuid }
        code: { type: string, maxLength: 20 }
        name: { type: string, maxLength: 100 }
        divisionId: { type: string, format: uuid, nullable: true }
        divisionName: { type: string, nullable: true }
        displayOrder: { type: integer, minimum: 0, maximum: 100000 }
        youngestAgeMonths: { type: integer, nullable: true, minimum: 0, maximum: 600 }
        oldestAgeMonths: { type: integer, nullable: true, minimum: 0, maximum: 600 }
        description: { type: string, nullable: true, maxLength: 500 }
        status: { type: string, enum: [active, inactive] }
        createdAt: { type: string, format: date-time }
        updatedAt: { type: string, format: date-time }""",
        input_required="code, name",
        input="""
        code: { type: string, maxLength: 20 }
        name: { type: string, maxLength: 100 }
        divisionId: { type: string, format: uuid, nullable: true, description: The school division this class belongs to. }
        displayOrder: { type: integer, minimum: 0, maximum: 100000, default: 0 }
        youngestAgeMonths: { type: integer, nullable: true, minimum: 0, maximum: 600 }
        oldestAgeMonths: { type: integer, nullable: true, minimum: 0, maximum: 600, description: Not below the youngest age. }
        description: { type: string, nullable: true, maxLength: 500 }
        status: { type: string, enum: [active, inactive], default: active }""",
    ),
    dict(
        stem="sections", nouns="sections", module="aca", name="Section", plural="Sections", path="/sections", idParam="sectionId",
        perm="aca.sections", pkg="sections", domain="Section", field="sections", noun="section", in_use=True,
        sort="code, name, createdAt",
        filters=[("status", "string", "enum: [active, inactive]")],
        entity_required="id, code, name, shortName, description, status, createdAt, updatedAt",
        entity="""
        id: { type: string, format: uuid }
        code: { type: string, maxLength: 20 }
        name: { type: string, maxLength: 100 }
        shortName: { type: string, nullable: true, maxLength: 20 }
        description: { type: string, nullable: true, maxLength: 500 }
        status: { type: string, enum: [active, inactive] }
        createdAt: { type: string, format: date-time }
        updatedAt: { type: string, format: date-time }""",
        input_required="code, name",
        input="""
        code: { type: string, maxLength: 20 }
        name: { type: string, maxLength: 100 }
        shortName: { type: string, nullable: true, maxLength: 20 }
        description: { type: string, nullable: true, maxLength: 500 }
        status: { type: string, enum: [active, inactive], default: active }""",
    ),
    dict(
        stem="subjects", nouns="subjects", module="aca", name="Subject", plural="Subjects", path="/subjects", idParam="subjectId",
        perm="aca.subjects", pkg="subjects", domain="Subject", field="subjects", noun="subject", in_use=True,
        sort="code, name, category, area, credits, createdAt",
        filters=[("status", "string", "enum: [active, inactive]"), ("category", "string", "")],
        entity_required="id, code, name, shortName, color, category, area, scholastic, coScholastic, nonScholastic, credits, description, status, createdAt, updatedAt",
        entity="""
        id: { type: string, format: uuid }
        code: { type: string, maxLength: 20 }
        name: { type: string, maxLength: 100 }
        shortName: { type: string, nullable: true, maxLength: 20 }
        color: { type: string, nullable: true, pattern: '^#[0-9A-Fa-f]{6}$' }
        category: { type: string, enum: [core, elective, language, optional, vocational] }
        area: { type: string, enum: [languages, mathematics, science, social_science, arts, physical_education, technology, vocational, life_skills, other] }
        scholastic: { type: boolean }
        coScholastic: { type: boolean }
        nonScholastic: { type: boolean }
        credits: { type: number, format: double, minimum: 0, maximum: 99.9 }
        description: { type: string, nullable: true, maxLength: 500 }
        status: { type: string, enum: [active, inactive] }
        createdAt: { type: string, format: date-time }
        updatedAt: { type: string, format: date-time }""",
        input_required="code, name, category, area, credits",
        input="""
        code: { type: string, maxLength: 20 }
        name: { type: string, maxLength: 100 }
        shortName: { type: string, nullable: true, maxLength: 20 }
        color: { type: string, nullable: true, pattern: '^#[0-9A-Fa-f]{6}$' }
        category: { type: string, enum: [core, elective, language, optional, vocational] }
        area: { type: string, enum: [languages, mathematics, science, social_science, arts, physical_education, technology, vocational, life_skills, other] }
        scholastic: { type: boolean, default: false }
        coScholastic: { type: boolean, default: false }
        nonScholastic: { type: boolean, default: false }
        credits: { type: number, format: double, minimum: 0, maximum: 99.9, description: Kept to one decimal. }
        description: { type: string, nullable: true, maxLength: 500 }
        status: { type: string, enum: [active, inactive], default: active }""",
    ),
]

STATUS = dict(n="status", k="enum", enum=["active", "inactive"], default="active")
YEAR = [dict(n="yearId", k="uuid", req=True), dict(n="yearName", k="string", ro=True)]

RESOURCES += [
    dict(
        stem="divisions", nouns="school divisions", module="aca", name="SchoolDivision", plural="SchoolDivisions", path="/school-divisions", idParam="divisionId",
        perm="aca.school_divisions", pkg="divisions", domain="Division", field="schoolDivisions", noun="school division", in_use=True,
        sort="code, name, displayOrder, createdAt",
        filters=[dict(n="status", k="enum", enum=["active", "inactive"])],
        fields=[
            dict(n="code", k="string", req=True, max=20),
            dict(n="name", k="string", req=True, max=100),
            dict(n="displayOrder", k="int", default=0, lo=0, hi=100000),
            dict(n="description", k="string?", max=500),
            STATUS,
        ],
    ),
    dict(
        stem="campuses", nouns="campuses", module="aca", name="Campus", plural="Campuses", path="/campuses", idParam="campusId",
        perm="aca.campuses", pkg="campuses", domain="Campus", field="campuses", noun="campus", in_use=False,
        sort="code, name, createdAt",
        filters=[dict(n="status", k="enum", enum=["active", "inactive"])],
        fields=[
            dict(n="code", k="string?", max=20),
            dict(n="name", k="string", req=True, max=100),
            dict(n="checkInRadiusM", k="int", req=True, lo=10, hi=5000, desc="Radius of the staff check-in circle in metres."),
            dict(n="latitude", k="number?", lo=-90, hi=90),
            dict(n="longitude", k="number?", lo=-180, hi=180, desc="Set together with latitude or leave both empty."),
            dict(n="staffDueIn", k="string?", pattern="^([01][0-9]|2[0-3]):[0-5][0-9]$", desc="HH:MM; only when staff of this campus are due in at a different time from the school."),
            dict(n="address", k="string?", max=300),
            dict(n="remarks", k="string?", max=500),
            STATUS,
        ],
    ),
    dict(
        stem="holidays", nouns="holidays", module="aca", name="Holiday", plural="Holidays", path="/holidays", idParam="holidayId",
        perm="aca.holiday_calendars", pkg="holidays", domain="Holiday", field="holidays", noun="holiday", in_use=False,
        sort="title, startDate, endDate, createdAt",
        filters=[dict(n="yearId", k="uuid"), dict(n="holidayType", k="enum", enum=["public", "school", "regional", "restricted", "other"]), dict(n="status", k="enum", enum=["active", "inactive"])],
        fields=YEAR + [
            dict(n="title", k="string", req=True, max=100),
            dict(n="holidayType", k="enum", req=True, enum=["public", "school", "regional", "restricted", "other"]),
            dict(n="startDate", k="date", req=True, desc="Inside the academic year unless the holiday recurs every year."),
            dict(n="endDate", k="date", req=True),
            dict(n="isOptional", k="bool", default=False, desc="Staff and students may choose to take it."),
            dict(n="isRecurringAnnual", k="bool", default=False),
            dict(n="applicableFor", k="string?", max=100, desc="Free text, for example a class group or campus."),
            dict(n="description", k="string?", max=500),
            STATUS,
        ],
    ),
    dict(
        stem="events", nouns="calendar events", module="aca", name="CalendarEvent", plural="CalendarEvents", path="/calendar-events", idParam="eventId",
        perm="aca.academic_calendars", pkg="events", domain="Event", field="calendarEvents", noun="calendar event", in_use=False,
        sort="title, startDate, endDate, createdAt",
        filters=[dict(n="yearId", k="uuid"), dict(n="eventType", k="enum", enum=["academic", "exam", "event", "meeting", "activity", "other"]), dict(n="status", k="enum", enum=["active", "inactive"])],
        fields=YEAR + [
            dict(n="title", k="string", req=True, max=100),
            dict(n="eventType", k="enum", req=True, enum=["academic", "exam", "event", "meeting", "activity", "other"]),
            dict(n="startDate", k="date", req=True, desc="Inside the academic year."),
            dict(n="endDate", k="date", req=True),
            dict(n="isAllDay", k="bool", default=True),
            dict(n="isInstructionalDay", k="bool", default=False, desc="Classes are held."),
            dict(n="isExaminationDay", k="bool", default=False),
            dict(n="venue", k="string?", max=100),
            dict(n="description", k="string?", max=500),
            STATUS,
        ],
    ),
    dict(
        stem="electives", nouns="elective groups", module="aca", name="ElectiveGroup", plural="ElectiveGroups", path="/elective-groups", idParam="groupId",
        perm="aca.elective_groups", pkg="electives", domain="Group", field="electiveGroups", noun="elective group", in_use=True,
        sort="code, name, displayOrder, createdAt",
        filters=[dict(n="status", k="enum", enum=["active", "inactive"])],
        fields=[
            dict(n="code", k="string?", max=20),
            dict(n="name", k="string", req=True, max=100),
            dict(n="minSubjects", k="int", req=True, lo=0, hi=50, desc="A student must take at least this many."),
            dict(n="maxSubjects", k="int", req=True, lo=1, hi=50, desc="A student may take at most this many; not below the minimum."),
            dict(n="enforceLimits", k="bool", default=True, desc="Refuse choices outside the limits."),
            dict(n="displayOrder", k="int", default=0, lo=0, hi=100000),
            dict(n="description", k="string?", max=500),
            STATUS,
        ],
    ),
]

RESOURCES += [
    dict(
        stem="classsections", nouns="class-section mappings", module="aca", name="ClassSectionMapping", plural="ClassSectionMappings", path="/class-section-mappings", idParam="mappingId",
        perm="aca.class_section_mappings", pkg="classsections", domain="ClassSection", field="classSectionMappings", noun="class-section mapping", in_use=True,
        sort="className, sectionName, capacity, createdAt",
        filters=[dict(n="yearId", k="uuid"), dict(n="classId", k="uuid"), dict(n="sectionId", k="uuid")],
        fields=YEAR + [
            dict(n="classId", k="uuid", req=True),
            dict(n="classCode", k="string", ro=True),
            dict(n="className", k="string", ro=True),
            dict(n="sectionId", k="uuid", req=True),
            dict(n="sectionCode", k="string", ro=True),
            dict(n="sectionName", k="string", ro=True),
            dict(n="capacity", k="int?", lo=1, hi=1000, desc="How many students the section can hold."),
            dict(n="roomId", k="uuid?", desc="The room the section normally uses."),
            dict(n="roomName", k="string?", ro=True),
            dict(n="remarks", k="string?", max=500),
        ],
    ),
    dict(
        stem="subjectclasses", nouns="subject-class mappings", module="aca", name="SubjectClassMapping", plural="SubjectClassMappings", path="/subject-class-mappings", idParam="mappingId",
        perm="aca.subject_class_mappings", pkg="subjectclasses", domain="SubjectClass", field="subjectClassMappings", noun="subject-class mapping", in_use=False,
        sort="className, subjectName, periodsPerWeek, createdAt",
        filters=[dict(n="yearId", k="uuid"), dict(n="classId", k="uuid"), dict(n="subjectId", k="uuid"), dict(n="sectionId", k="uuid")],
        fields=YEAR + [
            dict(n="classId", k="uuid", req=True),
            dict(n="classCode", k="string", ro=True),
            dict(n="className", k="string", ro=True),
            dict(n="subjectId", k="uuid", req=True),
            dict(n="subjectCode", k="string", ro=True),
            dict(n="subjectName", k="string", ro=True),
            dict(n="subjectArea", k="string", ro=True),
            dict(n="sectionId", k="uuid?", desc="Leave empty for the whole class. A section must already be mapped to the class for that year."),
            dict(n="sectionName", k="string?", ro=True),
            dict(n="periodsPerWeek", k="int?", lo=0, hi=60),
            dict(n="isElective", k="bool", default=False),
            dict(n="electiveGroupId", k="uuid?", desc="The elective group this subject is offered in (only for an elective subject). Students choose their subjects of a group from these (STU-04)."),
            dict(n="electiveGroupName", k="string?", ro=True),
            dict(n="isExamined", k="bool", default=True),
            dict(n="isAssessed", k="bool", default=True),
            dict(n="isGradeOnly", k="bool", default=False, desc="Reported as a grade, not marks."),
            dict(n="hasPractical", k="bool", default=False),
            dict(n="onReportCard", k="bool", default=True),
        ],
    ),
    dict(
        stem="textbooks", nouns="textbooks", module="aca", name="Textbook", plural="Textbooks", path="/textbooks", idParam="textbookId",
        perm="aca.textbooks", pkg="textbooks", domain="Textbook", field="textbooks", noun="textbook", in_use=True,
        sort="code, title, className, subjectName, createdAt",
        filters=[dict(n="classId", k="uuid"), dict(n="subjectId", k="uuid"), dict(n="status", k="enum", enum=["active", "inactive"])],
        fields=[
            dict(n="code", k="string", req=True, max=20),
            dict(n="title", k="string", req=True, max=200),
            dict(n="classId", k="uuid", req=True),
            dict(n="classCode", k="string", ro=True),
            dict(n="className", k="string", ro=True),
            dict(n="subjectId", k="uuid", req=True),
            dict(n="subjectCode", k="string", ro=True),
            dict(n="subjectName", k="string", ro=True),
            dict(n="publisher", k="string?", max=100),
            dict(n="author", k="string?", max=100),
            dict(n="isbn", k="string?", max=17, desc="10 to 17 digits, hyphens or an X."),
            dict(n="bookUrl", k="string?", max=500, desc="An online copy; must start with http:// or https://."),
            dict(n="notes", k="string?", max=500),
            STATUS,
            dict(n="chapterCount", k="int", ro=True),
            dict(n="periodsNeeded", k="int", ro=True, desc="Periods of the chapters that are not optional."),
        ],
    ),
    dict(
        stem="chapters", nouns="textbook chapters", module="aca", name="TextbookChapter", plural="TextbookChapters", path="/textbook-chapters", idParam="chapterId",
        perm="aca.textbook_chapters", pkg="chapters", domain="Chapter", field="textbookChapters", noun="textbook chapter", in_use=False,
        sort="sortOrder, title, periods, createdAt",
        filters=[dict(n="textbookId", k="uuid")],
        fields=[
            dict(n="textbookId", k="uuid", req=True),
            dict(n="textbookCode", k="string", ro=True),
            dict(n="textbookTitle", k="string", ro=True),
            dict(n="sortOrder", k="int", default=0, lo=0, hi=100000, desc="Position in the book."),
            dict(n="chapterNo", k="string?", max=20, desc="Unique within the book when given."),
            dict(n="title", k="string", req=True, max=200),
            dict(n="periods", k="int?", lo=0, hi=200),
            dict(n="fromPage", k="int?", lo=1, hi=10000),
            dict(n="toPage", k="int?", lo=1, hi=10000, desc="Not before the first page."),
            dict(n="isOptional", k="bool", default=False, desc="Dropped first when time is short; not counted in the periods a book needs."),
            dict(n="summary", k="string?", max=1000),
        ],
    ),
]

RESOURCES += [
    dict(
        stem="students", nouns="students", module="stu", name="Student", plural="Students", path="/students", idParam="studentId",
        perm="stu.students", pkg="students", domain="Student", field="students", noun="student", in_use=True, audit_read=True,
        sort="registrationCode, fullName, dateOfBirth, createdAt",
        filters=[dict(n="status", k="enum", enum=["active", "paused", "transferred", "alumni"]), dict(n="gender", k="enum", enum=["male", "female", "other"])],
        fields=[
            dict(n="registrationCode", k="string", req=True, max=30),
            dict(n="firstName", k="string", req=True, max=100),
            dict(n="middleName", k="string?", max=100),
            dict(n="lastName", k="string?", max=100),
            dict(n="fullName", k="string", ro=True),
            dict(n="gender", k="enum", req=True, enum=["male", "female", "other"]),
            dict(n="dateOfBirth", k="date", req=True, desc="Not in the future and not more than 30 years ago."),
            dict(n="admissionDate", k="date?"),
            dict(n="mobile", k="string?", max=20, desc="The number the school messages first."),
            dict(n="parentEmail", k="string?", max=254),
            dict(n="studentEmail", k="string?", max=254),
            dict(n="apaarId", k="string?", max=12, desc="12 digits."),
            dict(n="status", k="enum", enum=["active", "paused", "transferred", "alumni"], default="active"),
            dict(n="remarks", k="string?", max=500),
            dict(n="currentClassName", k="string?", ro=True, desc="From the enrollment in the current academic year."),
            dict(n="currentSectionName", k="string?", ro=True),
            dict(n="currentRollNumber", k="string?", ro=True),
        ],
    ),
    dict(
        stem="enrollments", nouns="student enrollments", module="stu", name="StudentEnrollment", plural="StudentEnrollments", path="/student-enrollments", idParam="enrollmentId",
        perm="stu.students", pkg="enrollments", domain="Enrollment", field="studentEnrollments", noun="student enrollment", in_use=False, audit_read=True,
        sort="studentName, className, sectionName, rollNumber, createdAt",
        filters=[dict(n="studentId", k="uuid"), dict(n="yearId", k="uuid"), dict(n="classId", k="uuid"), dict(n="sectionId", k="uuid"),
                 dict(n="status", k="enum", enum=["enrolled", "withdrawn", "completed"])],
        fields=[
            dict(n="studentId", k="uuid", req=True),
            dict(n="registrationCode", k="string", ro=True),
            dict(n="studentName", k="string", ro=True),
            dict(n="yearId", k="uuid", req=True),
            dict(n="yearName", k="string", ro=True),
            dict(n="classId", k="uuid", req=True),
            dict(n="className", k="string", ro=True),
            dict(n="sectionId", k="uuid", req=True, desc="Must already be mapped to the class for that year."),
            dict(n="sectionName", k="string", ro=True),
            dict(n="rollNumber", k="string?", max=20, desc="Unique within the class and section."),
            dict(n="enrollmentNumber", k="string?", max=30, desc="Unique across the institute."),
            dict(n="enrollmentDate", k="date?"),
            dict(n="status", k="enum", enum=["enrolled", "withdrawn", "completed"], default="enrolled"),
        ],
    ),
]

RESOURCES += [
    dict(
        stem="guardians", nouns="guardians", module="stu", name="Guardian", plural="Guardians", path="/guardians", idParam="guardianId",
        perm="stu.students", pkg="guardians", domain="Guardian", field="guardians", noun="guardian", in_use=True, audit_read=True,
        sort="name, phone, createdAt",
        filters=[dict(n="phone", k="string")],
        fields=[
            dict(n="name", k="string", req=True, max=150),
            dict(n="phone", k="string", req=True, max=20, desc="7 to 20 digits; may include +, spaces, brackets or hyphens."),
            dict(n="email", k="string?", max=254),
            dict(n="studentCount", k="int", ro=True, desc="How many students this guardian is linked to."),
        ],
    ),
    dict(
        stem="links", nouns="student guardians", module="stu", name="StudentGuardian", plural="StudentGuardians", path="/student-guardians", idParam="linkId",
        perm="stu.students", pkg="links", domain="Link", field="studentGuardians", noun="student guardian", in_use=False, audit_read=True,
        sort="studentName, guardianName, relation, createdAt",
        filters=[dict(n="studentId", k="uuid"), dict(n="guardianId", k="uuid")],
        fields=[
            dict(n="studentId", k="uuid", req=True),
            dict(n="registrationCode", k="string", ro=True),
            dict(n="studentName", k="string", ro=True),
            dict(n="guardianId", k="uuid", req=True),
            dict(n="guardianName", k="string", ro=True),
            dict(n="guardianPhone", k="string", ro=True),
            dict(n="relation", k="enum", req=True, enum=["father", "mother", "guardian", "grandparent", "sibling", "other"]),
            dict(n="isPrimary", k="bool", default=False, desc="A student has at most one primary guardian."),
            dict(n="isLegalCustody", k="bool", default=False),
            dict(n="canPickup", k="bool", default=True, desc="May collect the child from school."),
        ],
    ),
    dict(
        stem="addresses", nouns="student addresses", module="stu", name="StudentAddress", plural="StudentAddresses", path="/student-addresses", idParam="addressId",
        perm="stu.student_addresses", pkg="addresses", domain="Address", field="studentAddresses", noun="student address", in_use=False, audit_read=True,
        sort="studentName, kind, city, createdAt",
        filters=[dict(n="studentId", k="uuid"), dict(n="kind", k="enum", enum=["home", "mailing"])],
        fields=[
            dict(n="studentId", k="uuid", req=True),
            dict(n="registrationCode", k="string", ro=True),
            dict(n="studentName", k="string", ro=True),
            dict(n="kind", k="enum", req=True, enum=["home", "mailing"], desc="One of each kind per student."),
            dict(n="line1", k="string", req=True, max=200),
            dict(n="line2", k="string?", max=200),
            dict(n="city", k="string", req=True, max=100),
            dict(n="state", k="string?", max=100),
            dict(n="postcode", k="string?", max=10),
            dict(n="country", k="string", req=True, max=100, desc="Defaults to India on screens and in imports."),
        ],
    ),
]

RESOURCES += [
    dict(
        stem="enquiries", nouns="enquiries", module="adm", name="Enquiry", plural="Enquiries", path="/enquiries", idParam="enquiryId",
        perm="adm.enquiry", pkg="enquiries", domain="Enquiry", field="enquiries", noun="enquiry", in_use=False, audit_read=True,
        sort="code, childName, enquirerName, followUpDate, status, createdAt",
        filters=[
            dict(n="status", k="enum", enum=["new", "contacted", "visit_scheduled", "converted", "closed"]),
            dict(n="classId", k="uuid"),
            dict(n="source", k="enum", enum=["walk_in", "phone", "website", "referral", "social", "other"]),
            dict(n="followUpDue", k="bool"),
        ],
        fields=[
            dict(n="code", k="string", ro=True, desc="Numbered automatically (ENQ-000123) when the enquiry is created and never changed; unique and increasing in each institute. Enquiries from before automatic numbering keep the code the school typed."),
            dict(n="enquirerName", k="string", req=True, max=150, desc="The parent or guardian who enquired."),
            dict(n="phone", k="string", req=True, max=20, desc="7 to 20 digits; may include +, spaces, brackets or hyphens."),
            dict(n="email", k="string?", max=254),
            dict(n="childName", k="string", req=True, max=150),
            dict(n="dateOfBirth", k="date?", desc="Not in the future and not more than 30 years ago."),
            dict(n="classId", k="uuid?", desc="The class a place is sought in."),
            dict(n="classCode", k="string?", ro=True),
            dict(n="className", k="string?", ro=True),
            dict(n="yearId", k="uuid?", desc="The academic year a place is sought for."),
            dict(n="yearName", k="string?", ro=True),
            dict(n="source", k="enum", req=True, enum=["walk_in", "phone", "website", "referral", "social", "other"], desc="How the enquiry reached the school."),
            dict(n="status", k="enum", enum=["new", "contacted", "visit_scheduled", "converted", "closed"], default="new", desc="Converting to a registration comes with ADM-06; until then the status is set by hand."),
            dict(n="followUpDate", k="date?", desc="When to contact the family again."),
            dict(n="followUpDue", k="bool", ro=True, desc="True when the follow-up date is today or earlier (India time) and the enquiry is still new, contacted or visit_scheduled."),
            dict(n="notes", k="string?", max=1000),
            dict(n="assignedToId", k="uuid?", desc="The staff member following this enquiry up; not a parent or student account."),
            dict(n="assignedToName", k="string?", ro=True),
        ],
    ),
]

RESOURCES += [
    dict(
        stem="enquirydiscussions", nouns="enquiry discussions", module="adm", name="EnquiryDiscussion", plural="EnquiryDiscussions", path="/enquiry-discussions", idParam="discussionId",
        perm="adm.enquiry_discussions", pkg="enquirydiscussions", domain="Discussion", field="enquiryDiscussions", noun="enquiry discussion", in_use=False, audit_read=True,
        sort="contactedAt, enquiryCode, channel, outcome, nextFollowUpDate, createdAt",
        filters=[
            dict(n="enquiryId", k="uuid"),
            dict(n="channel", k="enum", enum=["call", "visit", "whatsapp", "email", "other"]),
            dict(n="outcome", k="enum", enum=["interested", "visit_scheduled", "call_back_later", "not_reachable", "not_interested", "other"]),
            dict(n="language", k="enum", enum=["en", "hi", "bn", "mr", "te", "ta", "gu", "ur", "kn", "ml", "or", "pa", "as", "other"]),
        ],
        fields=[
            dict(n="enquiryId", k="uuid", req=True, desc="The enquiry this contact was about."),
            dict(n="enquiryCode", k="string", ro=True),
            dict(n="enquiryChildName", k="string", ro=True),
            dict(n="contactedAt", k="datetime", req=True, desc="When the family was contacted (or contacted us). Not in the future."),
            dict(n="channel", k="enum", req=True, enum=["call", "visit", "whatsapp", "email", "other"]),
            dict(n="summary", k="string", req=True, max=200, desc="What was discussed, in a line."),
            dict(n="notes", k="string?", max=2000, desc="Fuller notes or a transcript."),
            dict(n="outcome", k="enum", req=True, enum=["interested", "visit_scheduled", "call_back_later", "not_reachable", "not_interested", "other"]),
            dict(n="nextFollowUpDate", k="date?", desc="When to contact the family next. Not before the day of this contact."),
            dict(n="updateEnquiryFollowUp", k="bool", wo=True, default=False, desc="When true, the enquiry's own follow-up date is set to nextFollowUpDate in the same save (nextFollowUpDate is then required)."),
            dict(n="language", k="enum", req=True, enum=["en", "hi", "bn", "mr", "te", "ta", "gu", "ur", "kn", "ml", "or", "pa", "as", "other"], desc="The language the conversation was held in (ISO 639-1 code, or other)."),
            dict(n="loggedById", k="uuid?", ro=True),
            dict(n="loggedByName", k="string?", ro=True),
        ],
    ),
]

RESOURCES += [
    dict(
        stem="registrations", nouns="student registrations", module="adm", name="StudentRegistration", plural="StudentRegistrations",
        path="/student-registrations", idParam="registrationId", perm="adm.student_registrations", pkg="registrations", domain="Registration",
        field="studentRegistrations", noun="student registration", in_use=True, audit_read=True, parity="Both",
        sort="applicationNumber, appliedOn, applicant, dateOfBirth, status, createdAt",
        filters=[
            dict(n="status", k="enum", enum=["submitted", "under_review", "accepted", "rejected", "withdrawn"]),
            dict(n="classId", k="uuid"),
            dict(n="yearId", k="uuid"),
        ],
        fields=[
            dict(n="applicationNumber", k="string", ro=True, desc="Given automatically, per institute (REG-000045); never changes and is not reused."),
            dict(n="appliedOn", k="date", req=True, desc="The day the family applied; not in the future (India time)."),
            dict(n="firstName", k="string", req=True, max=100),
            dict(n="middleName", k="string?", max=100),
            dict(n="lastName", k="string?", max=100),
            dict(n="fullName", k="string", ro=True),
            dict(n="dateOfBirth", k="date", req=True, desc="Not in the future and not more than 30 years ago."),
            dict(n="gender", k="string?", max=10, desc="male, female or other. May stay blank until admission."),
            dict(n="fatherName", k="string?", max=150),
            dict(n="motherName", k="string?", max=150),
            dict(n="guardianName", k="string?", max=150),
            dict(n="guardianPhone", k="string", req=True, max=20, desc="7 to 20 digits; may include +, spaces, brackets or hyphens."),
            dict(n="siblingStudentCode", k="string?", max=30, desc="The code of a brother or sister already studying here; it must match a student."),
            dict(n="classId", k="uuid", req=True, desc="The class a place is sought in."),
            dict(n="classCode", k="string", ro=True),
            dict(n="className", k="string", ro=True),
            dict(n="sectionId", k="uuid?", desc="Optional: allocated later. When given, it must be a section of this class in this academic year."),
            dict(n="sectionName", k="string?", ro=True),
            dict(n="yearId", k="uuid", req=True, desc="The academic year a place is sought for."),
            dict(n="yearName", k="string", ro=True),
            dict(n="status", k="enum", enum=["submitted", "under_review", "accepted", "rejected", "withdrawn"], default="submitted",
                 desc="Where the application stands. Becoming a student is a later step (admission, enrolment)."),
            dict(n="enquiryId", k="uuid?", ro=True, desc="The enquiry this registration was created from, if any."),
            dict(n="enquiryCode", k="string?", ro=True),
        ],
    ),
]

RESOURCES += [
    dict(
        stem="attendancestatuses", nouns="attendance statuses", module="att", name="AttendanceStatus", plural="AttendanceStatuses", path="/attendance-statuses", idParam="statusId",
        perm="att.attendance_statuses", pkg="attendancestatuses", domain="Status", field="attendanceStatuses", noun="attendance status", in_use=False,
        sort="code, name, category, displayOrder, createdAt",
        filters=[dict(n="category", k="enum", enum=["present", "absent", "late", "excused", "half_day", "holiday"]), dict(n="status", k="enum", enum=["active", "inactive"])],
        fields=[
            dict(n="code", k="string", req=True, max=20),
            dict(n="name", k="string", req=True, max=100),
            dict(n="shortName", k="string?", max=20),
            dict(n="category", k="enum", enum=["present", "absent", "late", "excused", "half_day", "holiday"], req=True, desc="What reports count it as."),
            dict(n="color", k="string", req=True, pattern="^#[0-9A-Fa-f]{6}$", desc="Hex colour such as #2E7D32."),
            dict(n="isDefault", k="bool", default=False, desc="The mark a student starts with. Only one status can be the default, and it must be active."),
            dict(n="displayOrder", k="int", default=0, lo=0, hi=100000),
            dict(n="description", k="string?", max=500),
            STATUS,
        ],
    ),
]

RESOURCES += [
    dict(
        stem="attendanceregisters", nouns="attendance registers", module="att", name="AttendanceRegister", plural="AttendanceRegisters", path="/attendance-registers", idParam="registerId",
        perm="att.attendance_registers", pkg="attendanceregisters", domain="Register", field="attendanceRegisters", noun="attendance register", in_use=False,
        sort="code, attendanceDate, className, sectionName, createdAt",
        filters=[dict(n="yearId", k="uuid"), dict(n="classId", k="uuid"), dict(n="sectionId", k="uuid"), dict(n="attendanceDate", k="string")],
        fields=[
            dict(n="code", k="string", ro=True, desc="Given automatically, per institute (ATR-000045); never changes and is not reused."),
            *YEAR,
            dict(n="classId", k="uuid", req=True),
            dict(n="classCode", k="string", ro=True),
            dict(n="className", k="string", ro=True),
            dict(n="sectionId", k="uuid", req=True),
            dict(n="sectionCode", k="string", ro=True),
            dict(n="sectionName", k="string", ro=True),
            dict(n="attendanceDate", k="date", req=True, desc="A day inside the academic year. One register per class section per day."),
        ],
    ),
]

RESOURCES += [
    dict(
        stem="entityconfigs", nouns="entity configs", module="ten", name="EntityConfig", plural="EntityConfigs", path="/entity-configs", idParam="configId",
        perm="ten.entity_configs", pkg="entityconfigs", domain="Config", field="entityConfigs", noun="entity config", in_use=False,
        sort="configType, code, name, sortOrder, createdAt",
        filters=[
            dict(n="configType", k="enum", enum=["house", "leave_reason", "visit_purpose", "document_kind", "complaint_type"]),
            dict(n="status", k="enum", enum=["active", "inactive"]),
        ],
        fields=[
            dict(n="configType", k="enum", enum=["house", "leave_reason", "visit_purpose", "document_kind", "complaint_type"], req=True, desc="Which list the entry belongs to."),
            dict(n="code", k="string", req=True, max=30),
            dict(n="name", k="string", req=True, max=100),
            dict(n="description", k="string?", max=500),
            dict(n="sortOrder", k="int", default=0, lo=0, hi=100000),
            STATUS,
        ],
    ),
]

RESOURCES += [
    dict(
        stem="studentabsences", nouns="student absences", module="att", name="StudentAbsence", plural="StudentAbsences", path="/student-absences", idParam="absenceId",
        perm="att.student_absences", pkg="studentabsences", domain="Absence", field="studentAbsences", noun="student absence", in_use=False, audit_read=True,
        sort="code, studentName, firstDayAway, lastDayAway, stage, createdAt",
        filters=[dict(n="studentId", k="uuid"), dict(n="stage", k="enum", enum=["reported", "excused", "not_excused"]), dict(n="excuseRequested", k="bool")],
        fields=[
            dict(n="code", k="string", ro=True, desc="Given automatically, per institute (ABS-000045); never changes and is not reused."),
            dict(n="studentId", k="uuid", req=True),
            dict(n="registrationCode", k="string", ro=True),
            dict(n="studentName", k="string", ro=True),
            dict(n="className", k="string?", ro=True, desc="The class the student is enrolled in now; empty when not enrolled."),
            dict(n="reason", k="string", req=True, max=500),
            dict(n="firstDayAway", k="date", req=True),
            dict(n="lastDayAway", k="date", req=True, desc="Not before the first day."),
            dict(n="excuseRequested", k="bool", default=False, desc="The family asks for the absence to be excused."),
            dict(n="stage", k="enum", enum=["reported", "excused", "not_excused"], default="reported", desc="Where the report stands; the school sets excused or not excused."),
            dict(n="reportedBy", k="string?", max=100, desc="Who told the school, for example the mother."),
            dict(n="note", k="string?", max=1000),
        ],
    ),
]

RESOURCES += [
    dict(
        stem="dailydiary", nouns="daily diary entries", module="aca", name="DailyDiaryEntry", plural="DailyDiaryEntries", path="/daily-diary-entries", idParam="entryId",
        perm="aca.daily_diary", pkg="dailydiary", domain="Entry", field="dailyDiary", noun="daily diary entry", in_use=False, conflicts=True,
        sort="date, period, className, subjectName, createdAt",
        filters=[dict(n="classSectionId", k="uuid"), dict(n="date", k="date"), dict(n="from", k="date"), dict(n="to", k="date")],
        fields=[
            dict(n="classSectionId", k="uuid", req=True, desc="A class-section mapping. A teacher may only use the class sections assigned to them."),
            dict(n="className", k="string", ro=True, desc="Class and section, for example 'Class 5 A'."),
            dict(n="date", k="date", req=True, desc="The school day the entry is for, inside the class section's academic year. The entry can be changed or deleted only on this day (India time); afterwards 409 day_closed."),
            dict(n="subjectId", k="uuid?"),
            dict(n="subjectName", k="string?", ro=True),
            dict(n="period", k="int?", lo=1, hi=12, desc="The period of the day; null means the whole day."),
            dict(n="taught", k="string?", max=2000, desc="What was taught."),
            dict(n="homework", k="string", req=True, max=2000),
            dict(n="homeworkDue", k="date?", desc="Not before the entry's date."),
            dict(n="familyNote", k="string?", max=1000, desc="A note for parents and students."),
            dict(n="teacherName", k="string?", ro=True, desc="Who wrote the entry."),
        ],
    ),
]


FREQUENCIES = ["once", "monthly", "quarterly", "half_yearly", "annually"]
APPLICABILITY = ["all", "new_students", "existing_students", "optional"]
STATUS_FILTER = dict(n="status", k="enum", enum=["active", "inactive"])

RESOURCES += [
    dict(
        stem="feecategories", nouns="fee categories", module="fee", name="FeeCategory", plural="FeeCategories", path="/fee-categories", idParam="categoryId",
        perm="fee.fee_category", pkg="feecategories", domain="Category", field="feeCategories", noun="fee category", in_use=True,
        sort="code, name, createdAt",
        filters=[STATUS_FILTER],
        fields=[
            dict(n="code", k="string", req=True, max=20),
            dict(n="name", k="string", req=True, max=100),
            dict(n="description", k="string?", max=500),
            STATUS,
        ],
    ),
    dict(
        stem="feetypes", nouns="fee types", module="fee", name="FeeType", plural="FeeTypes", path="/fee-types", idParam="feeTypeId",
        perm="fee.fee_types", pkg="feetypes", domain="FeeType", field="feeTypes", noun="fee type", in_use=True,
        sort="code, name, categoryName, frequency, createdAt",
        filters=[dict(n="categoryId", k="uuid"), dict(n="frequency", k="enum", enum=FREQUENCIES), dict(n="applicability", k="enum", enum=APPLICABILITY), STATUS_FILTER],
        fields=[
            dict(n="code", k="string", req=True, max=20),
            dict(n="name", k="string", req=True, max=100),
            dict(n="categoryId", k="uuid", req=True, desc="An active fee category."),
            dict(n="categoryName", k="string", ro=True),
            dict(n="frequency", k="enum", enum=FREQUENCIES, req=True, desc="How often it is billed."),
            dict(n="applicability", k="enum", enum=APPLICABILITY, req=True, desc="Who it is billed to: all students, only new or only existing ones, or those who opt in."),
            dict(n="isRefundable", k="bool", default=False),
            dict(n="description", k="string?", max=500),
            STATUS,
        ],
    ),
]


RESOURCES += [
    dict(
        stem="concessiontypes", nouns="concession types", module="fee", name="ConcessionType", plural="ConcessionTypes", path="/concession-types", idParam="concessionTypeId",
        perm="fee.concession_types", pkg="concessiontypes", domain="ConcessionType", field="concessionTypes", noun="concession type", in_use=False,
        sort="code, name, valueType, createdAt",
        filters=[dict(n="valueType", k="enum", enum=["fixed", "percentage"]), STATUS_FILTER],
        fields=[
            dict(n="code", k="string", req=True, max=20),
            dict(n="name", k="string", req=True, max=100),
            dict(n="valueType", k="enum", enum=["fixed", "percentage"], req=True, desc="A fixed amount or a percentage of the fee."),
            dict(n="defaultValue", k="int", req=True, lo=0, hi=1000000000, desc="Paise when fixed (₹1 = 100); basis points when a percentage (12.5% = 1250, at most 10000)."),
            dict(n="currency", k="string", ro=True, desc="Always INR."),
            dict(n="rteOnly", k="bool", default=False, desc="Only for students admitted under the Right to Education quota."),
            dict(n="description", k="string?", max=500),
            STATUS,
        ],
    ),
]


RESOURCES += [
    dict(
        stem="studentfeeelections", nouns="student fee elections", module="fee", name="StudentFeeElection", plural="StudentFeeElections", path="/student-fee-elections", idParam="electionId",
        perm="fee.student_fee_elections", pkg="studentfeeelections", domain="Election", field="studentFeeElections", noun="student fee election", in_use=False,
        sort="studentName, feeTypeName, electedOn, createdAt",
        filters=[dict(n="studentId", k="uuid"), dict(n="feeTypeId", k="uuid"), dict(n="yearId", k="uuid"), dict(n="scheduleId", k="uuid"), STATUS_FILTER],
        fields=[
            dict(n="studentId", k="uuid", req=True),
            dict(n="registrationCode", k="string", ro=True),
            dict(n="studentName", k="string", ro=True),
            dict(n="feeTypeId", k="uuid", req=True, desc="An active fee type whose applicability is optional."),
            dict(n="feeTypeCode", k="string", ro=True),
            dict(n="feeTypeName", k="string", ro=True),
            dict(n="yearId", k="uuid", req=True, desc="The academic year the student opts in for. One election per student, fee type and year (or schedule)."),
            dict(n="yearName", k="string", ro=True),
            dict(n="scheduleId", k="uuid?", desc="Required when the school records elections per fee schedule (GET /fee-settings): a schedule of the year that bills the fee type. Not allowed otherwise."),
            dict(n="scheduleName", k="string?", ro=True),
            dict(n="electedOn", k="date", req=True),
            dict(n="note", k="string?", max=500),
            STATUS,
        ],
    ),
]


RESOURCES += [
    dict(
        stem="transportfees", nouns="transport fees", module="fee", name="TransportFee", plural="TransportFees", path="/transport-fees", idParam="transportFeeId",
        perm="fee.transport_fees", pkg="transportfees", domain="Rate", field="transportFees", noun="transport fee", in_use=False,
        sort="code, amount, effectiveFrom, createdAt",
        filters=[dict(n="chargeType", k="enum", enum=["fixed", "per_km"]), dict(n="transportType", k="enum", enum=["bus", "van", "auto", "other"]), STATUS_FILTER,
                 dict(n="unlinked", k="bool")],
        fields=[
            dict(n="code", k="string", req=True, max=20),
            dict(n="chargeType", k="enum", enum=["fixed", "per_km"], req=True, desc="A fixed amount, or an amount per kilometre."),
            dict(n="transportType", k="enum", enum=["bus", "van", "auto", "other"], req=True),
            dict(n="amount", k="int", req=True, lo=1, hi=1000000000, desc="Paise (₹1 = 100); per kilometre when the charge type is per_km."),
            dict(n="currency", k="string", ro=True, desc="Always INR."),
            dict(n="billingFrequency", k="enum", enum=FREQUENCIES, req=True),
            dict(n="appliesTo", k="enum", enum=["all", "new_students", "existing_students", "transport_users", "route", "stop", "chosen_students"], req=True,
                 desc="With the transport module a route or stop rate names it by routeId or stopId; without it, in appliesToRef. Chosen students are listed in studentCodes."),
            dict(n="appliesToRef", k="string?", max=100,
                 desc="The route or stop name. Without the transport module: required for route and stop, ignored otherwise. With it: not used on input; returned as the name of the route or stop the rate points at, or the old text of a rate not yet linked (list them with unlinked=true). When the school gains the transport module, rates whose text is a route's (stop's) code, or the name of exactly one, are linked."),
            dict(n="routeId", k="uuid?",
                 desc="A route of the school; required for a route rate when the institute has the transport module, refused without it (module_off), ignored for other rates. An inactive route is refused (inactive) on create, and on update when the rate moves to it or is switched from inactive to active; a rate on a route made inactive later keeps it and can still be edited. A route a rate uses cannot be deleted."),
            dict(n="routeCode", k="string?", ro=True),
            dict(n="routeName", k="string?", ro=True),
            dict(n="stopId", k="uuid?",
                 desc="A stop of the school; required for a stop rate when the institute has the transport module, refused without it (module_off), ignored for other rates. An inactive stop is refused (inactive) on create, and on update when the rate moves to it or is switched from inactive to active; a rate on a stop made inactive later keeps it and can still be edited. A stop a rate uses cannot be deleted."),
            dict(n="stopCode", k="string?", ro=True),
            dict(n="stopName", k="string?", ro=True),
            dict(n="studentCodes", k="string?", max=6000, desc="Student codes separated by commas, spaces or new lines; required for chosen_students (at most 500), ignored otherwise. Returned sorted, comma-separated."),
            dict(n="effectiveFrom", k="date", req=True),
            dict(n="effectiveUntil", k="date?", desc="Not before the start; null = open-ended."),
            dict(n="remarks", k="string?", max=500),
            STATUS,
        ],
    ),
]


# Transport masters (TRN-13, TRN-14, TRN-15). Plain master data: which stops a route serves (TRN-19) and which vehicle
# runs it (TRN-16) are separate mappings, and drivers (TRN-11) carry the personal data, not vehicles.
RESOURCES += [
    dict(
        stem="transportstops", nouns="transport stops", module="trn", name="TransportStop", plural="TransportStops", path="/transport-stops", idParam="stopId",
        perm="trn.transport_stops", pkg="transportstops", domain="Stop", field="transportStops", noun="transport stop", in_use=True,
        sort="code, name, zone, createdAt",
        filters=[dict(n="zone", k="string"), STATUS_FILTER],
        fields=[
            dict(n="code", k="string", req=True, max=20),
            dict(n="name", k="string", req=True, max=100),
            dict(n="zone", k="string?", max=100, desc="Free text, for example North or Sector 21; used to group stops."),
            dict(n="landmark", k="string?", max=200),
            dict(n="latitude", k="number?", lo=-90, hi=90),
            dict(n="longitude", k="number?", lo=-180, hi=180, desc="Set together with latitude or leave both empty."),
            dict(n="description", k="string?", max=500),
            STATUS,
        ],
    ),
]

ROUTE_RUNS = ["pickup", "drop", "both"]
RESOURCES += [
    dict(
        stem="transportroutes", nouns="transport routes", module="trn", name="TransportRoute", plural="TransportRoutes", path="/transport-routes", idParam="routeId",
        perm="trn.transport_routes", pkg="transportroutes", domain="Route", field="transportRoutes", noun="transport route", in_use=True,
        sort="code, name, runs, distanceMeters, estimatedMinutes, createdAt",
        filters=[dict(n="runs", k="enum", enum=ROUTE_RUNS), dict(n="shift", k="string"), STATUS_FILTER],
        fields=[
            dict(n="code", k="string", req=True, max=20),
            dict(n="name", k="string", req=True, max=100),
            dict(n="runs", k="enum", enum=ROUTE_RUNS, req=True, desc="Which trips the route makes: the morning pickup, the drop after school, or both."),
            dict(n="origin", k="string", req=True, max=200),
            dict(n="destination", k="string", req=True, max=200),
            dict(n="distanceMeters", k="int", req=True, lo=1, hi=500000, desc="Approximate length in metres (12.5 km = 12500)."),
            dict(n="estimatedMinutes", k="int", req=True, lo=1, hi=600, desc="Estimated time for one trip, in minutes."),
            dict(n="shift", k="string?", max=30, desc="Optional, for example Morning shift. The list filter matches it ignoring case."),
            dict(n="description", k="string?", max=500),
            STATUS,
        ],
    ),
]

VEHICLE_TYPES = ["bus", "mini_bus", "van", "auto", "car", "other"]
FUEL_TYPES = ["diesel", "petrol", "cng", "lpg", "electric", "hybrid"]
VEHICLE_STATUSES = ["active", "under_maintenance", "inactive"]
DOCUMENT_STATUSES = ["valid", "expiring_soon", "expired"]
RESOURCES += [
    dict(
        stem="transportvehicles", nouns="transport vehicles", module="trn", name="TransportVehicle", plural="TransportVehicles", path="/transport-vehicles", idParam="vehicleId",
        perm="trn.transport_vehicles", pkg="transportvehicles", domain="Vehicle", field="transportVehicles", noun="transport vehicle", in_use=True,
        sort="code, registrationNumber, vehicleType, seatingCapacity, createdAt",
        filters=[dict(n="vehicleType", k="enum", enum=VEHICLE_TYPES), dict(n="fuelType", k="enum", enum=FUEL_TYPES), dict(n="isOwned", k="bool"),
                 dict(n="status", k="enum", enum=VEHICLE_STATUSES), dict(n="documentStatus", k="enum", enum=DOCUMENT_STATUSES)],
        fields=[
            dict(n="code", k="string", req=True, max=20, desc="The school's own fleet number, for example BUS-07."),
            dict(n="registrationNumber", k="string", req=True, max=15,
                 desc="The number on the plate, for example MH 12 AB 1234 or 22 BH 1234 AA: 4 to 15 letters, digits, spaces or hyphens, with at least one letter and one digit. Stored in capitals; unique in the institute ignoring spaces and hyphens."),
            dict(n="vehicleType", k="enum", enum=VEHICLE_TYPES, req=True),
            dict(n="make", k="string?", max=50),
            dict(n="model", k="string?", max=50),
            dict(n="color", k="string?", max=30),
            dict(n="seatingCapacity", k="int", req=True, lo=1, hi=100, desc="Seats for passengers, not counting the driver."),
            dict(n="fuelType", k="enum?", enum=FUEL_TYPES),
            dict(n="isOwned", k="bool", default=True, desc="Owned by the school; false when hired or contracted."),
            dict(n="fitnessExpiresOn", k="date?", desc="Last valid day of the fitness certificate."),
            dict(n="permitExpiresOn", k="date?", desc="Last valid day of the permit."),
            dict(n="insuranceExpiresOn", k="date?", desc="Last valid day of the insurance."),
            dict(n="pucExpiresOn", k="date?", desc="Last valid day of the pollution-under-control (PUC) certificate."),
            dict(n="documentStatus", k="enum?", enum=DOCUMENT_STATUSES, ro=True,
                 desc="From the earliest of the four dates, India time: expired after it, expiring_soon from 30 days before it, otherwise valid. Null when no date is recorded. The Transport managers (or, when the school has none, its Principals) are reminded 30 days before, 7 days before and on the day."),
            dict(n="description", k="string?", max=500),
            dict(n="status", k="enum", enum=VEHICLE_STATUSES, default="active"),
        ],
    ),
]

# Route mappings (TRN-19, TRN-16). Which stops a route serves, in order, and which vehicle runs it for which dates.
# Drivers and caretakers (TRN-11, TRN-12) are left out until HR employee records exist.
HHMM = "^([01][0-9]|2[0-3]):[0-5][0-9]$"
STOP_TYPES = ["pickup", "drop", "both"]
RESOURCES += [
    dict(
        stem="routestops", nouns="route stops", module="trn", name="TransportRouteStopMapping", plural="TransportRouteStopMappings", path="/transport-route-stop-mappings", idParam="mappingId",
        perm="trn.transport_route_stop_mappings", pkg="routestops", domain="RouteStop", field="transportRouteStopMappings", noun="route stop", in_use=False,
        sort="routeName, stopNumber, stopName, stopType, createdAt",
        filters=[dict(n="routeId", k="uuid"), dict(n="stopId", k="uuid"), dict(n="stopType", k="enum", enum=STOP_TYPES), STATUS_FILTER],
        fields=[
            dict(n="routeId", k="uuid", req=True, desc="Cannot change once added: remove the stop and add it to the other route."),
            dict(n="routeCode", k="string", ro=True),
            dict(n="routeName", k="string", ro=True),
            dict(n="stopId", k="uuid", req=True, desc="A stop is on a route at most once."),
            dict(n="stopCode", k="string", ro=True),
            dict(n="stopName", k="string", ro=True),
            dict(n="stopNumber", k="int", req=True, lo=0, hi=200,
                 desc="Position on the route, from 1. 0 adds the stop at the end. A number already taken moves that stop and the ones after it one place down."),
            dict(n="stopType", k="enum", enum=STOP_TYPES, req=True, desc="Whether students board here, get off here, or both."),
            dict(n="pickupArrival", k="string?", pattern=HHMM, desc="HH:MM. Pickup times must not go back as the stop number rises (active stops)."),
            dict(n="pickupDeparture", k="string?", pattern=HHMM, desc="HH:MM; not before the arrival."),
            dict(n="dropArrival", k="string?", pattern=HHMM,
                 desc="HH:MM. Drop times run one way along the active stops: never back, or never forward (a reverse evening run), as the stop number rises."),
            dict(n="dropDeparture", k="string?", pattern=HHMM, desc="HH:MM; not before the arrival."),
            dict(n="distanceFromPreviousMeters", k="int?", lo=0, hi=500000, desc="Whole metres from the stop before (1.2 km = 1200)."),
            dict(n="remarks", k="string?", max=500),
            STATUS,
        ],
    ),
]

# Staff duties (ACA-25 types, ACA-09 rosters, ACA-19 assignments). Times of day are "HH:MM" text, as on campuses.
HHMM = "^([01][0-9]|2[0-3]):[0-5][0-9]$"
DUTY_TIMES = [
    dict(n="startTime", k="string?", pattern=HHMM, desc="HH:MM, 24-hour. Set together with endTime or leave both empty."),
    dict(n="endTime", k="string?", pattern=HHMM, desc="HH:MM, 24-hour; after startTime."),
]
REPEATS = ["daily", "weekly", "monthly"]
ASSIGNMENT_STATUSES = ["scheduled", "done", "missed", "cancelled"]
WEEKDAYS = ["monday", "tuesday", "wednesday", "thursday", "friday", "saturday", "sunday"]
RESOURCES += [
    dict(
        stem="dutytypes", nouns="duty types", module="aca", name="DutyType", plural="DutyTypes", path="/duty-types", idParam="dutyTypeId",
        perm="aca.duty_types", pkg="dutytypes", domain="DutyType", field="dutyTypes", noun="duty type", in_use=True,
        sort="code, name, staffType, startTime, displayOrder, createdAt",
        filters=[dict(n="staffType", k="enum", enum=["teaching", "non_teaching", "any"]), STATUS_FILTER],
        fields=[
            dict(n="code", k="string", req=True, max=20),
            dict(n="name", k="string", req=True, max=100),
            dict(n="staffType", k="enum", enum=["teaching", "non_teaching", "any"], req=True, desc="Who may take this duty: teaching staff, non-teaching staff or anyone."),
            *DUTY_TIMES,
            dict(n="staffNeeded", k="int", req=True, lo=1, hi=100, desc="How many people the duty needs at a time."),
            dict(n="needsFreePeriod", k="bool", default=False, desc="The person on duty must have no class at that time."),
            dict(n="displayOrder", k="int", default=0, lo=0, hi=100000),
            dict(n="description", k="string?", max=500),
            STATUS,
        ],
    ),
    dict(
        stem="dutyrosters", nouns="duty rosters", module="aca", name="DutyRoster", plural="DutyRosters", path="/duty-rosters", idParam="dutyRosterId",
        perm="aca.duty_rosters", pkg="dutyrosters", domain="Roster", field="dutyRosters", noun="duty roster", in_use=False,
        sort="code, title, dutyTypeName, repeats, fromDate, createdAt",
        filters=[dict(n="dutyTypeId", k="uuid"), dict(n="repeats", k="enum", enum=REPEATS), STATUS_FILTER],
        fields=[
            dict(n="code", k="string", req=True, max=20),
            dict(n="title", k="string", req=True, max=100),
            dict(n="dutyTypeId", k="uuid", req=True, desc="An active duty type."),
            dict(n="dutyTypeName", k="string", ro=True),
            dict(n="repeats", k="enum", enum=REPEATS, req=True),
            dict(n="weekday", k="enum?", enum=WEEKDAYS, desc="Required when weekly; ignored (returned empty) otherwise."),
            dict(n="dayOfMonth", k="int?", lo=1, hi=31, desc="Required when monthly; ignored (returned empty) otherwise."),
            dict(n="fromDate", k="date", req=True),
            dict(n="untilDate", k="date?", desc="On or after fromDate; empty = no end."),
            *DUTY_TIMES,
            dict(n="includeClosedDays", k="bool", default=False, desc="The duty also runs on holidays and other days the school is closed."),
            dict(n="notes", k="string?", max=1000),
            STATUS,
            dict(n="staffUserIds", k="raw", wo=True, yaml="type: array, minItems: 0, maxItems: 50, items: { type: string, format: uuid }",
                 desc="The staff the roster rotates through, in order: 1 to 50 different active staff users whose staff type fits the duty type. Required while the roster is active. Saving the roster creates its duty assignments for the next 30 days.",
                 from_="optUUIDStrings(b.StaffUserIds)"),
            dict(n="staff", k="raw", ro=True, yaml="type: array, items: { $ref: '#/components/schemas/DutyRosterStaff' }",
                 desc="The staff in rotation order.", to="toGenDutyRosterStaff(d.Staff)"),
        ],
        extra_schemas="""    DutyRosterStaff:
      type: object
      required: [userId, name, position]
      properties:
        userId: { type: string, format: uuid }
        name: { type: string, description: "The staff member's display name." }
        position: { type: integer, minimum: 1, maximum: 50, description: "1 is first in the rotation." }
""",
    ),
    dict(
        stem="dutyassignments", nouns="duty assignments", module="aca", name="DutyAssignment", plural="DutyAssignments", path="/duty-assignments", idParam="dutyAssignmentId",
        perm="aca.duty_assignments", pkg="dutyassignments", domain="Assignment", field="dutyAssignments", noun="duty assignment", in_use=False,
        sort="dutyDate, startTime, dutyTypeName, staffName, status, createdAt",
        filters=[dict(n="fromDate", k="date"), dict(n="toDate", k="date"), dict(n="dutyTypeId", k="uuid"), dict(n="staffUserId", k="uuid"),
                 dict(n="rosterId", k="uuid"), dict(n="status", k="enum", enum=ASSIGNMENT_STATUSES)],
        fields=[
            dict(n="dutyDate", k="date", req=True),
            dict(n="dutyTypeId", k="uuid", req=True, desc="An active duty type."),
            dict(n="dutyTypeName", k="string", ro=True),
            dict(n="staffUserId", k="uuid", req=True, desc="An active staff user of the institute (GET /colleagues)."),
            dict(n="staffName", k="string", ro=True, desc="The staff member's display name."),
            *DUTY_TIMES,
            dict(n="remarks", k="string?", max=500),
            dict(n="status", k="enum", enum=ASSIGNMENT_STATUSES, default="scheduled", desc="Set by hand by the school."),
            dict(n="rosterId", k="uuid?", ro=True, desc="The duty roster that generated this assignment; empty when entered by hand."),
            dict(n="editedByHand", k="bool", ro=True, desc="A generated assignment that was changed through the API; saving its roster again leaves it alone."),
        ],
    ),
]

# EXM-10 examination types. Percentages are basis points.
RESOURCES += [
    dict(
        stem="examinationtypes", nouns="examination types", module="exm", name="ExaminationType", plural="ExaminationTypes", path="/examination-types", idParam="examinationTypeId",
        perm="exm.examination_types", pkg="examinationtypes", domain="ExaminationType", field="examinationTypes", noun="examination type", in_use=True,
        sort="code, name, weightage, createdAt",
        filters=[STATUS_FILTER],
        fields=[
            dict(n="code", k="string", req=True, max=20),
            dict(n="name", k="string", req=True, max=100),
            dict(n="weightage", k="int", req=True, lo=0, hi=10000, desc="Share in the final result, in basis points: 25% = 2500, at most 10000."),
            dict(n="gradeScaleId", k="uuid?", desc="Optional grade scale for examinations of this type, unless an examination names its own. An active scale."),
            dict(n="gradeScaleCode", k="string?", ro=True),
            dict(n="gradeScaleName", k="string?", ro=True),
            dict(n="description", k="string?", max=500),
            STATUS,
        ],
    ),
]

# EXM-07 grade scales and their bands. Percentages are basis points.
RESOURCES += [
    dict(
        stem="gradescales", nouns="grade scales", module="exm", name="GradeScale", plural="GradeScales", path="/grade-scales", idParam="scaleId",
        perm="exm.grade_scales", pkg="gradescales", domain="Scale", field="gradeScales", noun="grade scale", in_use=True,
        sort="code, name, createdAt",
        filters=[STATUS_FILTER],
        fields=[
            dict(n="code", k="string", req=True, max=20),
            dict(n="name", k="string", req=True, max=100),
            dict(n="description", k="string?", max=500),
            dict(n="bandCount", k="int", ro=True, desc="How many bands the scale has (GET /grade-scale-bands?scaleId=...)."),
            STATUS,
        ],
    ),
    dict(
        stem="gradescalebands", nouns="grade scale bands", module="exm", name="GradeScaleBand", plural="GradeScaleBands", path="/grade-scale-bands", idParam="bandId",
        perm="exm.grade_scales", pkg="gradebands", domain="Band", field="gradeScaleBands", noun="grade scale band", in_use=False,
        sort="grade, minPercent, maxPercent, gradePoint, createdAt",
        filters=[dict(n="scaleId", k="uuid")],
        fields=[
            dict(n="scaleId", k="uuid", req=True, desc="The grade scale the band belongs to."),
            dict(n="scaleName", k="string", ro=True),
            dict(n="grade", k="string", req=True, max=20, desc="The label, such as A1 or 7. Unique within the scale."),
            dict(n="minPercent", k="int", req=True, lo=0, hi=10000, desc="Lowest percentage, in basis points (91% = 9100), included."),
            dict(n="maxPercent", k="int", req=True, lo=0, hi=10000, desc="Highest percentage, in basis points (100% = 10000), included. Not below minPercent; bands of one scale must not overlap."),
            dict(n="gradePoint", k="number?", lo=0, hi=100, desc="Optional grade point, such as 10 or 3.7; at most two decimals."),
            dict(n="color", k="string?", pattern="^#[0-9A-Fa-f]{6}$", desc="Hex colour such as #2E7D32."),
            dict(n="remarks", k="string?", max=200),
        ],
    ),
]

ASSIGNMENT_TYPES = ["homework", "classwork", "project", "other"]
LIFECYCLES = ["draft", "published", "closed"]
# the assignments that assignment insights (ASG-01) count; the lists take the same filter so a drill-down matches
COUNTED = "true: only assignments published or closed and active, the ones assignment insights count; false: the others."

RESOURCES += [
    dict(
        stem="assignments", nouns="assignments", module="asg", name="Assignment", plural="Assignments", path="/assignments", idParam="assignmentId",
        perm="asg.assignments", pkg="assignments", domain="Assignment", field="assignments", noun="assignment", in_use=True, parity="Both",
        sort="code, title, dueOn, assignedOn, subjectName, lifecycle, createdAt",
        filters=[dict(n="yearId", k="uuid"), dict(n="classSectionId", k="uuid"), dict(n="subjectId", k="uuid"), dict(n="teacherId", k="uuid"),
                 dict(n="assignmentType", k="enum", enum=ASSIGNMENT_TYPES), dict(n="lifecycle", k="enum", enum=LIFECYCLES), STATUS_FILTER,
                 dict(n="dueFrom", k="date", desc="Due on or after this day."), dict(n="dueTo", k="date", desc="Due on or before this day."),
                 dict(n="counted", k="bool", desc=COUNTED)],
        fields=[
            dict(n="code", k="string", ro=True, desc="Given automatically, per institute (ASG-000045); never changes and is not reused."),
            dict(n="classSectionId", k="uuid", req=True, desc="The class section (GET /class-section-mappings) the assignment is set for; it fixes the year, class and section. A teacher may only use their own class sections. Cannot change once submissions are recorded."),
            dict(n="yearId", k="uuid", ro=True),
            dict(n="yearName", k="string", ro=True),
            dict(n="className", k="string", ro=True),
            dict(n="sectionName", k="string", ro=True),
            dict(n="subjectId", k="uuid", req=True, desc="An active subject."),
            dict(n="subjectName", k="string", ro=True),
            dict(n="teacherId", k="uuid", req=True, desc="The teacher who set it: an active staff member (GET /colleagues). Kept when that person is later deactivated."),
            dict(n="teacherName", k="string", ro=True),
            dict(n="title", k="string", req=True, max=200),
            dict(n="assignmentType", k="enum", enum=ASSIGNMENT_TYPES, default="homework"),
            dict(n="instructions", k="string?", max=4000),
            dict(n="assignedOn", k="date", req=True, desc="Inside the class section's academic year."),
            dict(n="dueOn", k="date", req=True, desc="Not before the assigned date."),
            dict(n="maxScore", k="number?", lo=0.01, hi=99999.99, desc="Highest score a submission can get, at most two decimals; empty when the work is not scored."),
            dict(n="allowLate", k="bool", default=False, desc="Students may hand in after the due date (applies to self-service submission)."),
            dict(n="allowChanges", k="bool", default=False, desc="Students may change their work after submitting (applies to self-service submission)."),
            dict(n="lifecycle", k="enum", enum=LIFECYCLES, default="draft", desc="Draft while it is being written, published when set for the class, closed when no more work is taken."),
            dict(n="submissionCount", k="int", ro=True, desc="Live submissions recorded for it."),
            STATUS,
        ],
    ),
    dict(
        stem="assignmentsubmissions", nouns="assignment submissions", module="asg", name="AssignmentSubmission", plural="AssignmentSubmissions", path="/assignment-submissions", idParam="submissionId",
        perm="asg.assignment_submissions", pkg="submissions", domain="Submission", field="assignmentSubmissions", noun="assignment submission", in_use=False, audit_read=True, parity="Both",
        sort="submittedOn, studentName, assignmentCode, stage, createdAt",
        filters=[dict(n="assignmentId", k="uuid"), dict(n="studentId", k="uuid"), dict(n="yearId", k="uuid"), dict(n="classSectionId", k="uuid"),
                 dict(n="stage", k="enum", enum=["submitted", "reviewed", "returned"]), dict(n="late", k="bool"),
                 dict(n="subjectId", k="uuid", desc="The assignment's subject."), dict(n="dueFrom", k="date", desc="The assignment is due on or after this day."),
                 dict(n="dueTo", k="date", desc="The assignment is due on or before this day."), dict(n="counted", k="bool", desc=COUNTED)],
        fields=[
            dict(n="assignmentId", k="uuid", req=True, desc="A live assignment; a teacher may only use those of their own class sections. Cannot change after creation."),
            dict(n="assignmentCode", k="string", ro=True),
            dict(n="assignmentTitle", k="string", ro=True),
            dict(n="dueOn", k="date", ro=True),
            dict(n="classSectionId", k="uuid", ro=True),
            dict(n="yearId", k="uuid", ro=True),
            dict(n="yearCode", k="string", ro=True),
            dict(n="studentId", k="uuid", req=True, desc="A student enrolled in the assignment's class section. One submission per student and assignment. Cannot change after creation."),
            dict(n="registrationCode", k="string", ro=True),
            dict(n="studentName", k="string", ro=True),
            dict(n="submittedOn", k="date", req=True, desc="Not before the assignment's assigned date."),
            dict(n="late", k="bool", ro=True, desc="Handed in after the due date."),
            dict(n="reference", k="string?", max=500, desc="Where the work is, for example a notebook page or a link."),
            dict(n="obtainedScore", k="number?", lo=0, hi=99999.99, desc="At most two decimals and not above the assignment's maximum score; only when the assignment is scored."),
            dict(n="stage", k="enum", enum=["submitted", "reviewed", "returned"], default="submitted", desc="Submitted, reviewed by the teacher, or returned to the student to redo."),
            dict(n="remarks", k="string?", max=1000),
            dict(n="text", k="string?", ro=True, desc="The text a parent or the student handed in from home (SLF-05); null for work the school recorded."),
            dict(n="source", k="enum", enum=["school", "family"], ro=True, desc="school: recorded by staff; family: handed in by a parent or the student through self-service (SLF-05)."),
        ],
    ),
]

CRT_KINDS = ["fee_receipt", "transfer_certificate"]

RESOURCES += [
    dict(
        stem="certificatetemplates", nouns="certificate templates", module="crt", name="CertificateTemplate", plural="CertificateTemplates", path="/certificate-templates", idParam="templateId",
        perm="crt.certificate_templates", pkg="certificatetemplates", domain="Template", field="certificateTemplates", noun="certificate template", in_use=False,
        sort="code, title, createdAt",
        filters=[STATUS_FILTER],
        fields=[
            dict(n="code", k="string", req=True, max=20),
            dict(n="title", k="string", req=True, max=150, desc="For example Bonafide Certificate."),
            dict(n="signedBy", k="string?", max=100, desc="The label under the signature line, for example Principal."),
            dict(n="printQr", k="bool", default=False, desc="Print a QR code on the certificate."),
            dict(n="salutation", k="string?", max=200, desc="For example To whom it may concern. Plain text; may use the placeholders."),
            dict(n="description", k="string?", max=500),
            dict(n="body", k="string", req=True, max=10000,
                 desc="Plain text, no HTML; a blank line starts a new paragraph. Placeholders such as {{student.name}} come from GET /certificate-templates/placeholders; an unknown one is refused (unknown_placeholder)."),
            STATUS,
        ],
    ),
    dict(
        stem="printtemplates", nouns="print templates", module="crt", name="PrintTemplate", plural="PrintTemplates", path="/print-templates", idParam="templateId",
        perm="crt.print_templates", pkg="printtemplates", domain="Template", field="printTemplates", noun="print template", in_use=False,
        sort="code, documentKind, title, createdAt",
        filters=[dict(n="documentKind", k="enum", enum=CRT_KINDS), dict(n="isDefault", k="bool"), STATUS_FILTER],
        fields=[
            dict(n="code", k="string", req=True, max=20),
            dict(n="documentKind", k="enum", enum=CRT_KINDS, req=True, desc="The printed document this template is for."),
            dict(n="title", k="string", req=True, max=150),
            dict(n="note", k="string?", max=1000, desc="Small print. Plain text; may use the tokens of the document kind (GET /print-templates/tokens/{kind})."),
            dict(n="noteOnlyWhenApplies", k="bool", default=False, desc="Print the note only when every token it uses has a value on that document. Needs a note."),
            dict(n="signedBy", k="string?", max=100, desc="The label under the signature line, for example Cashier."),
            dict(n="perPage", k="int", default=1, lo=1, hi=4, desc="Copies printed on one A4 page, for example 2 for a school copy and a parent copy."),
            dict(n="footerNote", k="string?", max=500, desc="Plain text; may use the tokens of the document kind."),
            dict(n="description", k="string?", max=500),
            dict(n="isDefault", k="bool", default=False, desc="Used for its document kind unless another is chosen. At most one default per document kind; it must be active."),
            dict(n="printQr", k="bool", default=False, desc="Print a QR code on the document."),
            STATUS,
        ],
    ),
    dict(
        stem="reportcardtemplates", nouns="report card templates", module="crt", name="ReportCardTemplate", plural="ReportCardTemplates", path="/report-card-templates", idParam="templateId",
        perm="crt.report_card_templates", pkg="reportcardtemplates", domain="Template", field="reportCardTemplates", noun="report card template", in_use=False,
        sort="code, title, classCode, createdAt",
        filters=[dict(n="classId", k="uuid"), STATUS_FILTER],
        fields=[
            dict(n="code", k="string", req=True, max=20),
            dict(n="title", k="string", req=True, max=150, desc="For example Term 1 Report Card."),
            dict(n="classId", k="uuid?", desc="The class this template is for; empty for every class."),
            dict(n="classCode", k="string?", ro=True),
            dict(n="termIds", k="uuid[]", items=12, desc="The academic terms this template covers, all of one academic year; empty for any term. Responses list only live terms, in date order."),
            dict(n="termCodes", k="string[]", ro=True, desc="Codes of termIds, in the same order."),
            dict(n="showAttendance", k="bool", default=False, desc="Print the student's attendance."),
            dict(n="showGradeLegend", k="bool", default=False, desc="Print the legend of the grade scale."),
            dict(n="showStudentPhoto", k="bool", default=False),
            dict(n="showBoardLogo", k="bool", default=False, desc="Print the board's logo next to the school's."),
            dict(n="signatures", k="string[]", items=4, desc="Who signs, in print order: codes from GET /report-card-templates/signature-options, each at most once."),
            dict(n="classTeacherBlankLine", k="bool", default=False, desc="Leave the class teacher's line blank for a pen signature, even when digital signatures are printed. Needs class_teacher in signatures."),
            dict(n="printDigitalSignatures", k="bool", default=False, desc="Print each signer's stored signature image above their line."),
            dict(n="footerNote", k="string?", max=500, desc="Plain text, no HTML."),
            dict(n="description", k="string?", max=500),
            dict(n="marksHeading", k="string?", max=100, desc="Heading of the marks grid, for example Scholastic Areas. Plain text."),
            dict(n="coScholasticHeading", k="string?", max=100, desc="Heading of the co-scholastic grid. Plain text."),
            dict(n="nonScholasticHeading", k="string?", max=100, desc="Heading of the non-scholastic grid. Plain text."),
            STATUS,
        ],
    ),
]


# EXM-02 examinations.
RESOURCES += [
    dict(
        stem="examinations", nouns="examinations", module="exm", name="Examination", plural="Examinations", path="/examinations", idParam="examinationId",
        perm="exm.examinations", pkg="examinations", domain="Examination", field="examinations", noun="examination", in_use=False,
        sort="title, examDate, className, sectionName, subjectName, examinationTypeCode, termTitle, createdAt",
        filters=[dict(n="yearId", k="uuid"), dict(n="termId", k="uuid"), dict(n="examinationTypeId", k="uuid"), dict(n="classId", k="uuid"),
                 dict(n="sectionId", k="uuid"), dict(n="subjectId", k="uuid"), dict(n="teacherId", k="uuid")],
        fields=[
            dict(n="title", k="string", req=True, max=150),
            dict(n="examinationTypeId", k="uuid", req=True, desc="An active examination type."),
            dict(n="examinationTypeCode", k="string", ro=True),
            dict(n="examinationTypeName", k="string", ro=True),
            dict(n="termId", k="uuid", req=True, desc="The academic term; the examination belongs to the term's academic year."),
            dict(n="termTitle", k="string", ro=True),
            dict(n="yearId", k="uuid", ro=True),
            dict(n="yearName", k="string", ro=True),
            dict(n="classId", k="uuid", req=True),
            dict(n="classCode", k="string", ro=True),
            dict(n="className", k="string", ro=True),
            dict(n="sectionId", k="uuid", req=True, desc="A section mapped to the class in the term's academic year."),
            dict(n="sectionCode", k="string", ro=True),
            dict(n="sectionName", k="string", ro=True),
            dict(n="subjectId", k="uuid", req=True),
            dict(n="subjectCode", k="string", ro=True),
            dict(n="subjectName", k="string", ro=True),
            dict(n="teacherId", k="uuid?", desc="An active staff member (GET /colleagues)."),
            dict(n="teacherName", k="string?", ro=True),
            dict(n="examDate", k="date", req=True, desc="A day inside the academic term."),
            dict(n="startTime", k="string?", pattern="^([01][0-9]|2[0-3]):[0-5][0-9]$", desc="24-hour HH:MM, India time."),
            dict(n="endTime", k="string?", pattern="^([01][0-9]|2[0-3]):[0-5][0-9]$", desc="24-hour HH:MM, after the start time; needs a start time."),
            dict(n="maxMarks", k="int", req=True, lo=1, hi=1000, desc="A whole number."),
            dict(n="passingMarks", k="number", req=True, lo=0, hi=1000, desc="Up to two decimals (32.5); not above maxMarks."),
            dict(n="gradeScaleId", k="uuid?", desc="Optional override of the examination type's grade scale. An active scale."),
            dict(n="gradeScaleCode", k="string?", ro=True),
            dict(n="gradeScaleName", k="string?", ro=True),
            dict(n="effectiveGradeScaleId", k="uuid?", ro=True, desc="The scale that applies: gradeScaleId, else the examination type's scale, else none."),
            dict(n="effectiveGradeScaleCode", k="string?", ro=True),
            dict(n="effectiveGradeScaleName", k="string?", ro=True),
        ],
    ),
]


# EXM-03 entrance exams: admission tests for applicants to an academic year.
RESOURCES += [
    dict(
        stem="entranceexams", nouns="entrance exams", module="exm", name="EntranceExam", plural="EntranceExams", path="/entrance-exams", idParam="entranceExamId",
        perm="exm.entrance_exams", pkg="entranceexams", domain="EntranceExam", field="entranceExams", noun="entrance exam", in_use=True,
        sort="code, title, examDate, createdAt",
        filters=[dict(n="yearId", k="uuid")],
        fields=[
            dict(n="code", k="string", ro=True, desc="Given automatically, per institute (EEX-000045); never changes and is not reused."),
            dict(n="yearId", k="uuid", req=True, desc="The academic year applicants are admitted to."),
            dict(n="yearName", k="string", ro=True),
            dict(n="title", k="string", req=True, max=150),
            dict(n="examDate", k="date", req=True, desc="May be before the academic year starts."),
            dict(n="examCentre", k="string?", max=200, desc="Where the exam is held."),
            dict(n="startTime", k="string", req=True, pattern="^([01][0-9]|2[0-3]):[0-5][0-9]$", desc="24-hour HH:MM, India time."),
            dict(n="endTime", k="string", req=True, pattern="^([01][0-9]|2[0-3]):[0-5][0-9]$", desc="24-hour HH:MM, after the start time."),
            dict(n="maxMarks", k="int", req=True, lo=1, hi=1000, desc="A whole number."),
            dict(n="passingMarks", k="number", req=True, lo=0, hi=1000, desc="Up to two decimals (32.5); not above maxMarks."),
            dict(n="instructions", k="string?", max=2000),
            dict(n="classCount", k="int", ro=True, desc="Classes the exam is mapped to (GET /entrance-exam-mappings)."),
        ],
    ),
]


# EXM-03 entrance exams (admission tests for applicants) and EXM-08 the classes each one is for.
RESOURCES += [
    dict(
        stem="entranceexammappings", nouns="entrance exam mappings", module="exm", name="EntranceExamMapping", plural="EntranceExamMappings", path="/entrance-exam-mappings", idParam="mappingId",
        perm="exm.entrance_exam_mapping", pkg="entranceexammappings", domain="Mapping", field="entranceExamMappings", noun="entrance exam mapping", in_use=False,
        sort="className, entranceExamCode, createdAt",
        filters=[dict(n="entranceExamId", k="uuid"), dict(n="yearId", k="uuid"), dict(n="classId", k="uuid")],
        fields=[
            dict(n="entranceExamId", k="uuid", req=True),
            dict(n="entranceExamCode", k="string", ro=True),
            dict(n="entranceExamTitle", k="string", ro=True),
            dict(n="yearId", k="uuid", ro=True, desc="The entrance exam's academic year."),
            dict(n="yearName", k="string", ro=True),
            dict(n="classId", k="uuid", req=True, desc="An active class. Applicants registered for this class in the exam's year take the exam."),
            dict(n="classCode", k="string", ro=True),
            dict(n="className", k="string", ro=True),
            dict(n="minAgeMonths", k="int?", lo=0, hi=360, desc="Youngest age allowed, in whole completed months on ageOnDate. Not above maxAgeMonths."),
            dict(n="maxAgeMonths", k="int?", lo=0, hi=360, desc="Oldest age allowed, in whole completed months on ageOnDate."),
            dict(n="ageOnDate", k="date?", desc="The date the age is measured on. Required when an age is given, and only then."),
        ],
    ),
]


RESOURCES += [
    dict(
        stem="routevehicles", nouns="route vehicles", module="trn", name="TransportRouteVehicleMapping", plural="TransportRouteVehicleMappings", path="/transport-route-vehicle-mappings", idParam="mappingId",
        perm="trn.transport_route_vehicle_mappings", pkg="routevehicles", domain="RouteVehicle", field="transportRouteVehicleMappings", noun="route vehicle", in_use=False,
        sort="routeName, vehicleCode, effectiveFrom, effectiveTo, createdAt",
        filters=[dict(n="routeId", k="uuid"), dict(n="vehicleId", k="uuid"), STATUS_FILTER],
        fields=[
            dict(n="routeId", k="uuid", req=True),
            dict(n="routeCode", k="string", ro=True),
            dict(n="routeName", k="string", ro=True),
            dict(n="vehicleId", k="uuid", req=True,
                 desc="A vehicle serves one route at a time: two active assignments of one vehicle may not share a day. A route may have several vehicles. "
                      "An active assignment needs a vehicle that is not inactive (vehicle_inactive); one under maintenance is allowed."),
            dict(n="vehicleCode", k="string", ro=True),
            dict(n="registrationNumber", k="string", ro=True),
            dict(n="seats", k="int", ro=True, desc="The vehicle's seating capacity."),
            dict(n="vehicleStatus", k="enum", enum=VEHICLE_STATUSES, ro=True, desc="A conflict when not active: the vehicle is under maintenance or out of use."),
            dict(n="effectiveFrom", k="date", req=True),
            dict(n="effectiveTo", k="date?", desc="The last day, included. Empty: until further notice."),
            dict(n="morningTripStart", k="string?", pattern=HHMM, desc="HH:MM."),
            dict(n="eveningTripStart", k="string?", pattern=HHMM, desc="HH:MM."),
            STATUS,
            dict(n="remarks", k="string?", max=500),
            dict(n="otherVehiclesOnRoute", k="int", ro=True,
                 desc="A conflict to check when above 0: other active vehicles assigned to the same route on a day of this assignment. Always 0 for an inactive one."),
        ],
    ),
]


def lower_first(s):
    return s[0].lower() + s[1:]


def upper_first(s):
    return s[0].upper() + s[1:]


def contract(r):
    n, pl, perm = r["name"], r["plural"], r["perm"]
    ops = dict(list=f"list{pl}", get=f"get{n}", create=f"create{n}", update=f"update{n}", delete=f"delete{n}")
    common = "../components/common.yaml#/components"
    filt = ""
    for fname, ftype, extra in r.get("filters_contract", r["filters"]):
        schema = f"type: {ftype}" + (f", {extra}" if extra else "")
        filt += f"        - name: {fname}\n          in: query\n          schema: {{ {schema} }}\n"

    def errs(codes):
        names = {"400": "BadRequest", "401": "Unauthorized", "403": "Forbidden", "404": "NotFound", "409": "Conflict"}
        return "".join(f"        '{c}':\n          $ref: '{common}/responses/{names[c]}'\n" for c in codes)

    def hdr(op, summary, perm_action, extra=""):
        return (f"      operationId: {ops[op]}\n      summary: {summary}\n      tags: [{r['module']}]\n"
                f"      x-permission: {perm}.{perm_action}\n      x-module: {r['module']}\n      x-parity: {r.get('parity', 'Companion')}\n{extra}")

    body = f"""# Generated by scripts/gen_resources.py from the {n} definition. Do not edit by hand.
paths:
  {r['path']}:
    get:
{hdr('list', f"List {r['nouns']}", 'view', f'''      parameters:
        - $ref: '{common}/parameters/Page'
        - $ref: '{common}/parameters/PageSize'
        - name: sort
          in: query
          description: Comma-separated keys, `-` prefix for descending. Allowed `{r['sort']}`.
          schema: {{ type: string }}
        - $ref: '{common}/parameters/Search'
{filt}''')}      responses:
        '200':
          description: One page.
          content:
            application/json:
              schema:
                $ref: '#/components/schemas/{n}Page'
{errs(['400', '401', '403', '404'])}    post:
{hdr('create', f"Add a {r['noun']}", 'create')}      requestBody:
        required: true
        content:
          application/json:
            schema:
              $ref: '#/components/schemas/{n}Input'
      responses:
        '201':
          description: Created.
          content:
            application/json:
              schema:
                $ref: '#/components/schemas/{n}'
{errs(['400', '401', '403', '404'])}  {r['path']}/{{{r['idParam']}}}:
    parameters:
      - name: {r['idParam']}
        in: path
        required: true
        schema: {{ type: string, format: uuid }}
    get:
{hdr('get', f"Get a {r['noun']}", 'view')}      responses:
        '200':
          description: The {r['noun']}.
          content:
            application/json:
              schema:
                $ref: '#/components/schemas/{n}'
{errs(['401', '403', '404'])}    put:
{hdr('update', f"Replace a {r['noun']}'s fields", 'edit')}      requestBody:
        required: true
        content:
          application/json:
            schema:
              $ref: '#/components/schemas/{n}Input'
      responses:
        '200':
          description: Updated.
          content:
            application/json:
              schema:
                $ref: '#/components/schemas/{n}'
{errs(['400', '401', '403', '404'] + (['409'] if r.get('conflicts') else []))}    delete:
{hdr('delete', f"Delete a {r['noun']} (soft delete; its code can be reused)", 'delete')}      responses:
        '204':
          description: Deleted.
{errs(['401', '403', '404'] + (['409'] if r['in_use'] or r.get('conflicts') else []))}components:
  schemas:
    {n}:
      type: object
      required: [{r['entity_required']}]
      properties:{r['entity']}
    {n}Input:
      type: object
      description: Every field is replaced on update. Blank optional text is stored as null.
      required: [{r['input_required']}]
      properties:{r['input']}
    {n}Page:
      type: object
      required: [items, page]
      properties:
        items:
          type: array
          items: {{ $ref: '#/components/schemas/{n}' }}
        page:
          $ref: '{common}/schemas/PageInfo'
{r.get('extra_schemas', '')}"""
    return body


def handlers(r):
    n, pl, pkg, dom, fld = r["name"], r["plural"], r["pkg"], r["domain"], r["field"]
    ln = lower_first(n)
    idf = upper_first(r["idParam"])
    svc = f"{n}Service"
    bad = lambda op: (f"gen.{op}400ApplicationProblemPlusJSONResponse{{BadRequestApplicationProblemPlusJSONResponse: "
                      f"gen.BadRequestApplicationProblemPlusJSONResponse(%s)}}")
    nf = lambda op: (f"gen.{op}404ApplicationProblemPlusJSONResponse{{NotFoundApplicationProblemPlusJSONResponse: "
                     f"gen.NotFoundApplicationProblemPlusJSONResponse(problemBody(http.StatusNotFound, \"not_found\", \"\"))}}")
    L, G, C, U, D = f"List{pl}", f"Get{n}", f"Create{n}", f"Update{n}", f"Delete{n}"
    in_use = ""
    if r["in_use"]:
        in_use = f"""	var inUse resource.InUseError
	if errors.As(err, &inUse) {{
		return gen.{D}409ApplicationProblemPlusJSONResponse{{ConflictApplicationProblemPlusJSONResponse: gen.ConflictApplicationProblemPlusJSONResponse(
			problemBody(http.StatusConflict, "in_use", inUse.Message))}}, nil
	}}
"""
    # conflicts=True: the service may refuse a replace or a delete with resource.ConflictError (a rule about the record's
    # state, such as "only on its own day"); the API answers 409 with the error's code.
    conflict = lambda op: ""
    if r.get("conflicts"):
        conflict = lambda op: f"""	var conflict resource.ConflictError
	if errors.As(err, &conflict) {{
		return gen.{op}409ApplicationProblemPlusJSONResponse{{ConflictApplicationProblemPlusJSONResponse: gen.ConflictApplicationProblemPlusJSONResponse(
			problemBody(http.StatusConflict, conflict.Code, conflict.Message))}}, nil
	}}
"""
    return f'''// Code generated by scripts/gen_resources.py from the {n} definition; DO NOT EDIT.

package apiv1

import (
	"context"
	"errors"
	"net/http"

	"github.com/Shivamhk25/shikshit-backend/backend/internal/api/gen"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/modules/{r['module']}/{pkg}"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/audit"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/crud"
	"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/resource"
)

var _ = resource.ErrNotFound

// {svc} is what the {r['noun']} operations need ({pkg}.Service satisfies it).
type {svc} interface {{
{('	ListAudited(ctx context.Context, actor audit.Actor, q crud.ListQuery, f ' + pkg + '.Filter) (crud.Page[' + pkg + '.' + dom + '], error)' + chr(10) + '	View(ctx context.Context, actor audit.Actor, id string) (' + pkg + '.' + dom + ', error)') if r.get('audit_read') else ('	List(ctx context.Context, q crud.ListQuery, f ' + pkg + '.Filter) (crud.Page[' + pkg + '.' + dom + '], error)' + chr(10) + '	Get(ctx context.Context, id string) (' + pkg + '.' + dom + ', error)')}
	Create(ctx context.Context, actor audit.Actor, in {pkg}.Input) ({pkg}.{dom}, error)
	Update(ctx context.Context, actor audit.Actor, id string, in {pkg}.Input) ({pkg}.{dom}, error)
	Delete(ctx context.Context, actor audit.Actor, id string) error
}}

// With{pl} enables the {r['path']} operations.
func With{pl}(s {svc}) Option {{ return func(h *Handler) {{ h.{fld} = s }} }}

// {L} implements GET {r['path']}.
func (h *Handler) {L}(ctx context.Context, req gen.{L}RequestObject) (gen.{L}ResponseObject, error) {{
	if h.{fld} == nil {{
		return nil, errNotConfigured
	}}
	q, qerr := listQuery(req.Params.Page, req.Params.PageSize, req.Params.Sort, req.Params.Q, {pkg}.SortKeys, {pkg}.DefaultSort)
	if qerr != nil {{
		return {bad(L) % "validationProblem(qerr)"}, nil
	}}
	f, ferr := {ln}Filter(req.Params)
	if ferr != nil {{
		return {bad(L) % "validationProblem(ferr)"}, nil
	}}
	p, err := h.{fld}.{"ListAudited(ctx, actorFrom(ctx), q, f)" if r.get("audit_read") else "List(ctx, q, f)"}
	if err != nil {{
		return nil, err
	}}
	out := gen.{n}Page{{Items: make([]gen.{n}, len(p.Items)), Page: gen.PageInfo{{Number: p.Page, Size: p.Size, Total: p.Total}}}}
	for i, it := range p.Items {{
		out.Items[i] = toGen{n}(it)
	}}
	return gen.{L}200JSONResponse(out), nil
}}

// {G} implements GET {r['path']}/{{{r['idParam']}}}.
func (h *Handler) {G}(ctx context.Context, req gen.{G}RequestObject) (gen.{G}ResponseObject, error) {{
	if h.{fld} == nil {{
		return nil, errNotConfigured
	}}
	it, err := h.{fld}.{"View(ctx, actorFrom(ctx), req." + idf + ".String())" if r.get("audit_read") else "Get(ctx, req." + idf + ".String())"}
	if errors.Is(err, resource.ErrNotFound) {{
		return {nf(G)}, nil
	}}
	if err != nil {{
		return nil, err
	}}
	return gen.{G}200JSONResponse(toGen{n}(it)), nil
}}

// {C} implements POST {r['path']}.
func (h *Handler) {C}(ctx context.Context, req gen.{C}RequestObject) (gen.{C}ResponseObject, error) {{
	if h.{fld} == nil {{
		return nil, errNotConfigured
	}}
	if req.Body == nil {{
		return {bad(C) % 'problemBody(http.StatusBadRequest, "validation_failed", "A request body is required.")'}, nil
	}}
	it, err := h.{fld}.Create(ctx, actorFrom(ctx), {ln}Input(*req.Body))
	var fe crud.FieldErrors
	if errors.As(err, &fe) {{
		return {bad(C) % "validationProblem(fe)"}, nil
	}}
	if err != nil {{
		return nil, err
	}}
	return gen.{C}201JSONResponse(toGen{n}(it)), nil
}}

// {U} implements PUT {r['path']}/{{{r['idParam']}}}.
func (h *Handler) {U}(ctx context.Context, req gen.{U}RequestObject) (gen.{U}ResponseObject, error) {{
	if h.{fld} == nil {{
		return nil, errNotConfigured
	}}
	if req.Body == nil {{
		return {bad(U) % 'problemBody(http.StatusBadRequest, "validation_failed", "A request body is required.")'}, nil
	}}
	it, err := h.{fld}.Update(ctx, actorFrom(ctx), req.{idf}.String(), {ln}Input(*req.Body))
{conflict(U)}	var fe crud.FieldErrors
	switch {{
	case errors.As(err, &fe):
		return {bad(U) % "validationProblem(fe)"}, nil
	case errors.Is(err, resource.ErrNotFound):
		return {nf(U)}, nil
	case err != nil:
		return nil, err
	}}
	return gen.{U}200JSONResponse(toGen{n}(it)), nil
}}

// {D} implements DELETE {r['path']}/{{{r['idParam']}}}.
func (h *Handler) {D}(ctx context.Context, req gen.{D}RequestObject) (gen.{D}ResponseObject, error) {{
	if h.{fld} == nil {{
		return nil, errNotConfigured
	}}
	err := h.{fld}.Delete(ctx, actorFrom(ctx), req.{idf}.String())
	if errors.Is(err, resource.ErrNotFound) {{
		return {nf(D)}, nil
	}}
{in_use}{conflict(D)}	if err != nil {{
		return nil, err
	}}
	return gen.{D}204Response{{}}, nil
}}
'''


RESOURCES += [
    dict(
        stem="conduct", nouns="student conduct records", module="stu", name="StudentConductRecord", plural="StudentConductRecords", path="/student-conduct-records", idParam="recordId",
        perm="stu.student_conduct", pkg="conduct", domain="Record", field="studentConduct", noun="conduct record", in_use=False, audit_read=True,
        sort="studentName, kind, severity, happenedOn, createdAt",
        filters=[dict(n="studentId", k="uuid"), dict(n="kind", k="enum", enum=["merit", "misconduct"]), dict(n="severity", k="enum", enum=["minor", "moderate", "major"])],
        fields=[
            dict(n="studentId", k="uuid", req=True),
            dict(n="registrationCode", k="string", ro=True),
            dict(n="studentName", k="string", ro=True),
            dict(n="kind", k="enum", req=True, enum=["merit", "misconduct"]),
            dict(n="category", k="string?", max=100),
            dict(n="severity", k="enum", req=True, enum=["minor", "moderate", "major"]),
            dict(n="happenedOn", k="date", req=True, desc="Not in the future (India time)."),
            dict(n="description", k="string?", max=2000, desc="What happened."),
            dict(n="actionTaken", k="string?", max=1000),
            dict(n="familyInformed", k="bool", desc="True once the family has been told."),
        ],
    ),
]

BROADCAST_AUDIENCES = ["everyone", "roles", "class_sections"]
BROADCAST_STATUSES = ["draft", "scheduled", "sent"]

RESOURCES += [
    dict(
        stem="circulars", nouns="circulars", module="com", name="Circular", plural="Circulars", path="/circulars", idParam="circularId",
        perm="com.circulars", pkg="circulars", domain="Item", field="circulars", noun="circular", in_use=False, conflicts=True, parity="Both",
        sort="title, importance, sendAt, status, sentAt, createdAt",
        filters=[dict(n="status", k="enum", enum=BROADCAST_STATUSES), dict(n="importance", k="enum", enum=["normal", "important", "urgent"])],
        fields=[
            dict(n="title", k="string", req=True, max=120),
            dict(n="body", k="string", req=True, max=5000, desc="The notice."),
            dict(n="summary", k="string?", max=200, desc="One line shown in lists and notifications; when empty the start of the notice is used."),
            dict(n="importance", k="enum", enum=["normal", "important", "urgent"], default="normal", desc="How loud: normal, important or urgent."),
            dict(n="sendAt", k="datetime?", desc="When it goes out once published. Empty or in the past means straight away; a later time schedules it."),
            dict(n="channels", k="string[]", items=2, desc="How it goes: one or both of in_app and email (GET /circulars/channels says which the school can use). At least one."),
            dict(n="audienceKind", k="enum", enum=BROADCAST_AUDIENCES, req=True, desc="Who it is for: everyone with an active account, the holders of some roles, or the families and students of some class sections."),
            dict(n="audienceIds", k="uuid[]", items=200, desc="Role ids (audienceKind roles) or class-section mapping ids (class_sections); at least one for those two kinds, none for everyone."),
            dict(n="status", k="enum", enum=BROADCAST_STATUSES, ro=True, desc="draft until published; scheduled while waiting for sendAt; sent once delivered. Only a draft can be changed; a sent circular cannot be deleted."),
            dict(n="sentAt", k="datetime?", ro=True),
            dict(n="reachedCount", k="int", ro=True, desc="How many people it was delivered to; 0 until sent."),
        ],
    ),
]

RESOURCES += [
    dict(
        stem="instantmessages", nouns="instant messages", module="com", name="InstantMessage", plural="InstantMessages", path="/instant-messages", idParam="messageId",
        perm="com.instant_messages", pkg="instantmessages", domain="Item", field="instantMessages", noun="instant message", in_use=False, conflicts=True, parity="Both",
        sort="title, sendAt, status, sentAt, createdAt",
        filters=[dict(n="status", k="enum", enum=BROADCAST_STATUSES)],
        fields=[
            dict(n="title", k="raw", yaml="type: string, maxLength: 120, default: ''", to="d.Title", from_="str(b.Title)", desc="The headline; optional. The notification and email say 'New message' when it is empty."),
            dict(n="body", k="string", req=True, max=1000, desc="The message."),
            dict(n="sendAt", k="datetime?", desc="Send it later: when it goes out once published. Empty or in the past means straight away."),
            dict(n="channels", k="string[]", items=2, desc="How it goes: one or both of in_app and email (GET /instant-messages/channels says which the school can use). At least one."),
            dict(n="audienceKind", k="enum", enum=BROADCAST_AUDIENCES, req=True, desc="Who it is for: everyone with an active account, the holders of some roles, or the families and students of some class sections."),
            dict(n="audienceIds", k="uuid[]", items=200, desc="Role ids (audienceKind roles) or class-section mapping ids (class_sections); at least one for those two kinds, none for everyone."),
            dict(n="status", k="enum", enum=BROADCAST_STATUSES, ro=True, desc="draft until published; scheduled while waiting for sendAt; sent once delivered. Only a draft can be changed; a sent message cannot be deleted."),
            dict(n="sentAt", k="datetime?", ro=True),
            dict(n="reachedCount", k="int", ro=True, desc="How many people it was delivered to; 0 until sent."),
        ],
    ),
]


def main():
    go_files = []
    for r in RESOURCES:
        if "fields" in r:
            schemas(r)
            mp = ROOT / "internal/api/v1" / f"{r['stem']}_map_gen.go"
            mp.write_text(
                f"// Code generated by scripts/gen_resources.py from the {r['name']} definition; DO NOT EDIT.\n\npackage apiv1\n\n"
                f'import (\n\t"github.com/Shivamhk25/shikshit-backend/backend/internal/api/gen"\n\t"github.com/Shivamhk25/shikshit-backend/backend/internal/modules/{r["module"]}/{r["pkg"]}"\n\t"github.com/Shivamhk25/shikshit-backend/backend/internal/platform/crud"\n)\n'
                + maps(r)
            )
            go_files.append(str(mp))
        (ROOT / "api/openapi/modules" / f"{r['module']}-{r['stem']}.yaml").write_text(contract(r))
        path = ROOT / "internal/api/v1" / f"{r['stem']}_gen.go"
        path.write_text(handlers(r))
        go_files.append(str(path))
    # keep the output gofmt-clean so regenerating never produces noise in diffs
    subprocess.run(["gofmt", "-w", *go_files], check=True)
    print(f"generated {len(RESOURCES)} resources")


if __name__ == "__main__":
    main()
